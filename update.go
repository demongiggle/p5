package main

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"strings"
	"time"

	"golang.org/x/mod/semver"
)

const releaseRepo = "demongiggle/p5"

// Release builds set version with -ldflags. Go module installs carry their own version.
var version string

func installedVersion() string {
	if version != "" {
		return version
	}
	if info, ok := debug.ReadBuildInfo(); ok && info.Main.Version != "" && info.Main.Version != "(devel)" {
		return info.Main.Version
	}
	return "dev"
}

func selfUpdate(ctx context.Context, out io.Writer) error {
	if runtime.GOOS != "linux" || (runtime.GOARCH != "amd64" && runtime.GOARCH != "arm64") {
		return fmt.Errorf("no p5 updates available for %s/%s", runtime.GOOS, runtime.GOARCH)
	}
	executable, err := os.Executable()
	if err != nil {
		return fmt.Errorf("locate p5 executable: %w", err)
	}
	client := &http.Client{Timeout: 60 * time.Second}
	arch := runtime.GOARCH
	// Releases ship the binary inside a .tar.gz so the execute bit survives the
	// download; fall back to the raw binary from older releases.
	return updateExecutable(ctx, client, executable, installedVersion(), []string{"p5_linux_" + arch + ".tar.gz", "p5_linux_" + arch}, out)
}

type releaseAsset struct {
	Name   string `json:"name"`
	Size   int64  `json:"size"`
	Digest string `json:"digest"`
}

func updateExecutable(ctx context.Context, client *http.Client, executable, current string, assetNames []string, out io.Writer) error {
	body, err := updateGET(ctx, client, "https://api.github.com/repos/"+releaseRepo+"/releases/latest", "application/vnd.github+json")
	if err != nil {
		return fmt.Errorf("check latest p5 release: %w", err)
	}
	defer body.Close()
	var release struct {
		Tag    string         `json:"tag_name"`
		Assets []releaseAsset `json:"assets"`
	}
	if err := json.NewDecoder(io.LimitReader(body, 1<<20)).Decode(&release); err != nil {
		return fmt.Errorf("read latest p5 release: %w", err)
	}
	latest := "v" + strings.TrimPrefix(release.Tag, "v")
	if !semver.IsValid(latest) {
		return fmt.Errorf("unsupported p5 release tag %q", release.Tag)
	}
	installed := "v" + strings.TrimPrefix(current, "v")
	if semver.IsValid(installed) && semver.Compare(installed, latest) >= 0 {
		fmt.Fprintf(out, "p5 %s is up to date (latest release %s)\n", current, release.Tag)
		return nil
	}

	for _, assetName := range assetNames {
		for _, asset := range release.Assets {
			if asset.Name != assetName {
				continue
			}
			target, err := filepath.EvalSymlinks(executable)
			if err != nil {
				return fmt.Errorf("resolve p5 executable: %w", err)
			}
			// Only fetch the selected tag and platform asset from p5's release repository.
			url := "https://github.com/" + releaseRepo + "/releases/download/" + release.Tag + "/" + asset.Name
			if err := installReleaseAsset(ctx, client, url, target, asset); err != nil {
				return fmt.Errorf("install %s: %w", asset.Name, err)
			}
			fmt.Fprintf(out, "updated p5 at %s from %s to %s\n", target, current, release.Tag)
			return nil
		}
	}
	return fmt.Errorf("release %s has no asset named %s", release.Tag, strings.Join(assetNames, " or "))
}

func updateGET(ctx context.Context, client *http.Client, url, accept string) (io.ReadCloser, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", accept)
	req.Header.Set("User-Agent", "p5-update")
	res, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	if res.StatusCode != http.StatusOK {
		res.Body.Close()
		return nil, fmt.Errorf("GitHub returned %s", res.Status)
	}
	return res.Body, nil
}

// maxDownloadSize bounds a release asset; maxBinarySize bounds the extracted
// executable so a hostile archive cannot exhaust the disk.
const (
	maxDownloadSize = 128 << 20
	maxBinarySize   = 128 << 20
	maxExtractSize  = 512 << 20
)

func installReleaseAsset(ctx context.Context, client *http.Client, url, target string, asset releaseAsset) error {
	if asset.Size <= 0 || asset.Size > maxDownloadSize {
		return fmt.Errorf("invalid release asset size %d", asset.Size)
	}
	info, err := os.Stat(target)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("%s is not a regular file", target)
	}
	dir := filepath.Dir(target)
	payload, err := downloadAsset(ctx, client, url, dir, asset)
	if err != nil {
		return err
	}
	defer os.Remove(payload)
	if strings.HasSuffix(asset.Name, ".tar.gz") {
		extracted, err := extractTarballBinary(payload, dir)
		if err != nil {
			return err
		}
		defer os.Remove(extracted)
		payload = extracted
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return installFile(payload, target, info.Mode().Perm())
}

// downloadAsset fetches the asset into a temporary file in dir, verifying the
// byte count and, when present, the GitHub digest. The caller removes the file.
func downloadAsset(ctx context.Context, client *http.Client, url, dir string, asset releaseAsset) (string, error) {
	body, err := updateGET(ctx, client, url, "application/octet-stream")
	if err != nil {
		return "", err
	}
	defer body.Close()
	tmp, err := os.CreateTemp(dir, ".p5-update-*")
	if err != nil {
		return "", err
	}
	hash := sha256.New()
	n, err := io.Copy(io.MultiWriter(tmp, hash), io.LimitReader(body, asset.Size+1))
	if err != nil {
		tmp.Close()
		os.Remove(tmp.Name())
		return "", err
	}
	if n != asset.Size {
		tmp.Close()
		os.Remove(tmp.Name())
		return "", fmt.Errorf("expected %d bytes, received %d", asset.Size, n)
	}
	if asset.Digest != "" && asset.Digest != fmt.Sprintf("sha256:%x", hash.Sum(nil)) {
		tmp.Close()
		os.Remove(tmp.Name())
		return "", errors.New("downloaded asset does not match the release digest")
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		os.Remove(tmp.Name())
		return "", err
	}
	if err := tmp.Close(); err != nil {
		os.Remove(tmp.Name())
		return "", err
	}
	return tmp.Name(), nil
}

// extractTarballBinary writes the p5 binary from a .tar.gz asset to a
// temporary file in dir and returns its path. The caller removes the file.
// Only a regular member named p5 (any directory prefix) is accepted.
func extractTarballBinary(archive, dir string) (string, error) {
	member, err := findP5Member(archive)
	if err != nil {
		return "", err
	}
	f, err := os.Open(archive)
	if err != nil {
		return "", err
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		return "", fmt.Errorf("open gzip archive: %w", err)
	}
	tr := tar.NewReader(io.LimitReader(gz, maxExtractSize))
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return "", fmt.Errorf("read tar archive: %w", err)
		}
		if hdr.Name != member {
			continue
		}
		if hdr.Size > maxBinarySize {
			return "", fmt.Errorf("p5 binary in archive is too large (%d bytes)", hdr.Size)
		}
		bin, err := os.CreateTemp(dir, ".p5-update-bin-*")
		if err != nil {
			return "", err
		}
		n, err := io.Copy(bin, io.LimitReader(tr, maxBinarySize+1))
		if err != nil || n != hdr.Size {
			bin.Close()
			os.Remove(bin.Name())
			if err != nil {
				return "", err
			}
			return "", fmt.Errorf("p5 binary in archive is truncated (%d of %d bytes)", n, hdr.Size)
		}
		if err := bin.Sync(); err != nil {
			bin.Close()
			os.Remove(bin.Name())
			return "", err
		}
		if err := bin.Close(); err != nil {
			os.Remove(bin.Name())
			return "", err
		}
		return bin.Name(), nil
	}
	return "", fmt.Errorf("archive member %q not found", member)
}

// findP5Member scans the archive headers and returns the name of the regular
// p5 member to install.
func findP5Member(archive string) (string, error) {
	f, err := os.Open(archive)
	if err != nil {
		return "", err
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		return "", fmt.Errorf("open gzip archive: %w", err)
	}
	tr := tar.NewReader(io.LimitReader(gz, maxExtractSize))
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return "", fmt.Errorf("read tar archive: %w", err)
		}
		if hdr.Typeflag != tar.TypeReg && hdr.Typeflag != tar.TypeRegA {
			continue
		}
		if path.Base(hdr.Name) == "p5" {
			return hdr.Name, nil
		}
	}
	return "", fmt.Errorf("archive does not contain a p5 binary")
}

// installFile sets perm on payload, fsyncs it and atomically renames it onto
// target.
func installFile(payload, target string, perm os.FileMode) error {
	if err := os.Chmod(payload, perm); err != nil {
		return err
	}
	f, err := os.OpenFile(payload, os.O_RDWR, 0)
	if err != nil {
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(payload, target)
}
