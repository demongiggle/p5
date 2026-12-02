package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type updateTransport func(*http.Request) (*http.Response, error)

func (f updateTransport) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

func tarGz(t *testing.T, name, content string) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	if err := tw.WriteHeader(&tar.Header{Name: name, Mode: 0755, Size: int64(len(content)), Typeflag: tar.TypeReg}); err != nil {
		t.Fatal(err)
	}
	if _, err := tw.Write([]byte(content)); err != nil {
		t.Fatal(err)
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestUpdateExecutable(t *testing.T) {
	const tag = "v1.10.0"
	const binary = "new executable"
	binaryDigest := func(b []byte) string { return fmt.Sprintf("sha256:%x", sha256.Sum256(b)) }
	tarAsset := "p5_linux_arm64.tar.gz"
	rawAsset := "p5_linux_arm64"
	tarPayload := tarGz(t, "p5", binary)
	dirTarPayload := tarGz(t, "./p5", binary)
	otherPayload := tarGz(t, "other/file.txt", "not a binary")
	corruptPayload := []byte("not a gzip stream")

	for _, tc := range []struct {
		name      string
		current   string
		assets    []releaseAsset
		payloads  map[string][]byte
		downloads int
		wantURL   string
		wantError bool
		installed bool
	}{
		{"upgrade", "v1.9.0", []releaseAsset{{Name: tarAsset, Size: int64(len(tarPayload)), Digest: binaryDigest(tarPayload)}}, map[string][]byte{tarAsset: tarPayload}, 1, "", false, true},
		{"directory member", "dev", []releaseAsset{{Name: tarAsset, Size: int64(len(dirTarPayload)), Digest: binaryDigest(dirTarPayload)}}, map[string][]byte{tarAsset: dirTarPayload}, 1, "", false, true},
		{"dev build", "dev", []releaseAsset{{Name: tarAsset, Size: int64(len(tarPayload))}}, map[string][]byte{tarAsset: tarPayload}, 1, "", false, true},
		{"prerelease to stable", "1.10.0-rc.1", []releaseAsset{{Name: tarAsset, Size: int64(len(tarPayload)), Digest: binaryDigest(tarPayload)}}, map[string][]byte{tarAsset: tarPayload}, 1, "", false, true},
		{"current", "1.10.0", []releaseAsset{{Name: tarAsset, Size: int64(len(tarPayload)), Digest: binaryDigest(tarPayload)}}, map[string][]byte{tarAsset: tarPayload}, 0, "", false, false},
		{"newer", "v1.11.0", []releaseAsset{{Name: tarAsset, Size: int64(len(tarPayload)), Digest: binaryDigest(tarPayload)}}, map[string][]byte{tarAsset: tarPayload}, 0, "", false, false},
		{"missing platform", "dev", []releaseAsset{{Name: "p5_linux_amd64.tar.gz", Size: 1, Digest: ""}}, nil, 0, "", true, false},
		{"incomplete", "dev", []releaseAsset{{Name: tarAsset, Size: int64(len(tarPayload)), Digest: binaryDigest(tarPayload)}}, map[string][]byte{tarAsset: tarPayload[:len(tarPayload)-10]}, 1, "", true, false},
		{"digest mismatch", "dev", []releaseAsset{{Name: tarAsset, Size: int64(len(tarPayload)), Digest: binaryDigest(bytes.ToUpper(tarPayload))}}, map[string][]byte{tarAsset: tarPayload}, 1, "", true, false},
		{"raw fallback", "dev", []releaseAsset{{Name: rawAsset, Size: int64(len(binary)), Digest: binaryDigest([]byte(binary))}}, map[string][]byte{rawAsset: []byte(binary)}, 1, rawAsset, false, true},
		{"prefers tarball over raw", "dev", []releaseAsset{
			{Name: rawAsset, Size: int64(len("raw binary")), Digest: binaryDigest([]byte("raw binary"))},
			{Name: tarAsset, Size: int64(len(tarPayload)), Digest: binaryDigest(tarPayload)},
		}, map[string][]byte{rawAsset: []byte("raw binary"), tarAsset: tarPayload}, 1, tarAsset, false, true},
		{"corrupt tarball", "dev", []releaseAsset{{Name: tarAsset, Size: int64(len(corruptPayload)), Digest: binaryDigest(corruptPayload)}}, map[string][]byte{tarAsset: corruptPayload}, 1, "", true, false},
		{"tarball without p5", "dev", []releaseAsset{{Name: tarAsset, Size: int64(len(otherPayload)), Digest: binaryDigest(otherPayload)}}, map[string][]byte{tarAsset: otherPayload}, 1, "", true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			target := filepath.Join(dir, "installed")
			link := filepath.Join(dir, "p5")
			if err := os.WriteFile(target, []byte("original"), 0751); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(target, link); err != nil {
				t.Fatal(err)
			}

			downloads := 0
			downloadURL := ""
			client := &http.Client{Transport: updateTransport(func(req *http.Request) (*http.Response, error) {
				var body string
				switch {
				case req.URL.String() == "https://api.github.com/repos/demongiggle/p5/releases/latest":
					assets, err := json.Marshal(tc.assets)
					if err != nil {
						t.Fatal(err)
					}
					body = fmt.Sprintf(`{"tag_name":%q,"assets":%s}`, tag, assets)
				case strings.HasPrefix(req.URL.String(), "https://github.com/demongiggle/p5/releases/download/"+tag+"/"):
					name := strings.TrimPrefix(req.URL.String(), "https://github.com/demongiggle/p5/releases/download/"+tag+"/")
					payload, ok := tc.payloads[name]
					if !ok {
						t.Fatalf("unexpected download %s", req.URL)
					}
					downloads++
					downloadURL = name
					return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(bytes.NewReader(payload))}, nil
				default:
					t.Fatalf("unexpected request %s", req.URL)
				}
				return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body))}, nil
			})}
			var out bytes.Buffer
			err := updateExecutable(context.Background(), client, link, tc.current, []string{tarAsset, rawAsset}, &out)
			if (err != nil) != tc.wantError || downloads != tc.downloads {
				t.Fatalf("downloads = %d, err = %v", downloads, err)
			}
			if tc.wantURL != "" && downloadURL != tc.wantURL {
				t.Fatalf("downloaded %q, want %q", downloadURL, tc.wantURL)
			}
			want := "original"
			if tc.installed {
				want = binary
			}
			data, err := os.ReadFile(target)
			if err != nil || string(data) != want {
				t.Fatalf("target = %q, err = %v", data, err)
			}
			if _, err := os.Readlink(link); err != nil {
				t.Fatal(err)
			}
			info, err := os.Stat(target)
			if err != nil || info.Mode().Perm() != 0751 {
				t.Fatalf("target permissions changed: %v, %v", info, err)
			}
			entries, err := os.ReadDir(dir)
			if err != nil || len(entries) != 2 {
				t.Fatalf("unexpected directory contents: %v, %v", entries, err)
			}
			if !tc.wantError && !strings.Contains(out.String(), tag) {
				t.Errorf("command output = %q", out.String())
			}
		})
	}
}

func TestUpdateCLI(t *testing.T) {
	var out bytes.Buffer
	if err := run(context.Background(), []string{"update", "extra"}, &out); err == nil || !strings.Contains(err.Error(), "usage: p5 update") {
		t.Fatalf("unexpected argument result: %v", err)
	}
	if err := run(context.Background(), []string{"--version"}, &out); err != nil || strings.TrimSpace(out.String()) != "p5 "+installedVersion() {
		t.Fatalf("version output %q, err = %v", out.String(), err)
	}
}
