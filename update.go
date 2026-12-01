package main

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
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
	return updateExecutable(ctx, client, executable, installedVersion(), "p5_linux_"+runtime.GOARCH, out)
}

type releaseAsset struct {
	Name   string `json:"name"`
	Size   int64  `json:"size"`
	Digest string `json:"digest"`
}

func updateExecutable(ctx context.Context, client *http.Client, executable, current, assetName string, out io.Writer) error {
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

	for _, asset := range release.Assets {
		if asset.Name != assetName {
			continue
		}
		target, err := filepath.EvalSymlinks(executable)
		if err != nil {
			return fmt.Errorf("resolve p5 executable: %w", err)
		}
		// Only fetch the selected tag and platform binary from p5's release repository.
		url := "https://github.com/" + releaseRepo + "/releases/download/" + release.Tag + "/" + asset.Name
		if err := installReleaseAsset(ctx, client, url, target, asset); err != nil {
			return fmt.Errorf("install %s: %w", asset.Name, err)
		}
		fmt.Fprintf(out, "updated p5 at %s from %s to %s\n", target, current, release.Tag)
		return nil
	}
	return fmt.Errorf("release %s has no asset named %s", release.Tag, assetName)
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

func installReleaseAsset(ctx context.Context, client *http.Client, url, target string, asset releaseAsset) error {
	if asset.Size <= 0 || asset.Size > 128<<20 {
		return fmt.Errorf("invalid release asset size %d", asset.Size)
	}
	info, err := os.Stat(target)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("%s is not a regular file", target)
	}
	body, err := updateGET(ctx, client, url, "application/octet-stream")
	if err != nil {
		return err
	}
	defer body.Close()
	tmp, err := os.CreateTemp(filepath.Dir(target), ".p5-update-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	defer tmp.Close()

	hash := sha256.New()
	n, err := io.Copy(io.MultiWriter(tmp, hash), io.LimitReader(body, asset.Size+1))
	if err != nil {
		return err
	}
	if n != asset.Size {
		return fmt.Errorf("expected %d bytes, received %d", asset.Size, n)
	}
	if asset.Digest != "" && asset.Digest != fmt.Sprintf("sha256:%x", hash.Sum(nil)) {
		return errors.New("downloaded binary does not match the release digest")
	}
	if err := tmp.Chmod(info.Mode().Perm()); err != nil {
		return err
	}
	if err := tmp.Sync(); err != nil {
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), target)
}
