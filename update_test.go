package main

import (
	"bytes"
	"context"
	"crypto/sha256"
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

func TestUpdateExecutable(t *testing.T) {
	const tag = "v1.10.0"
	const asset = "p5_linux_arm64"
	const binary = "new executable"
	digest := fmt.Sprintf("sha256:%x", sha256.Sum256([]byte(binary)))

	for _, tc := range []struct {
		name, current, asset, payload, digest string
		downloads                             int
		wantError, installed                  bool
	}{
		{"upgrade", "v1.9.0", asset, binary, digest, 1, false, true},
		{"dev build", "dev", asset, binary, "", 1, false, true},
		{"prerelease to stable", "1.10.0-rc.1", asset, binary, digest, 1, false, true},
		{"current", "1.10.0", asset, "", "", 0, false, false},
		{"newer", "v1.11.0", asset, "", "", 0, false, false},
		{"missing platform", "dev", "p5_linux_amd64", "", "", 0, true, false},
		{"incomplete", "dev", asset, binary[:5], digest, 1, true, false},
		{"digest mismatch", "dev", asset, strings.ToUpper(binary), digest, 1, true, false},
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
			client := &http.Client{Transport: updateTransport(func(req *http.Request) (*http.Response, error) {
				var body string
				switch req.URL.String() {
				case "https://api.github.com/repos/demongiggle/p5/releases/latest":
					body = fmt.Sprintf(`{"tag_name":%q,"assets":[{"name":%q,"size":%d,"digest":%q}]}`, tag, tc.asset, len(binary), tc.digest)
				case "https://github.com/demongiggle/p5/releases/download/v1.10.0/p5_linux_arm64":
					downloads++
					body = tc.payload
				default:
					t.Fatalf("unexpected request %s", req.URL)
				}
				return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body))}, nil
			})}
			var out bytes.Buffer
			err := updateExecutable(context.Background(), client, link, tc.current, asset, &out)
			if (err != nil) != tc.wantError || downloads != tc.downloads {
				t.Fatalf("downloads = %d, err = %v", downloads, err)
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
