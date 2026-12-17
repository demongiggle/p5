package main

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// A P4DIFF-configured `p4 diff` runs the external program, which can be a
// graphical tool that waits forever for interaction the dashboard cannot
// provide. Detail must strip P4DIFF so previews use p4's built-in diff.
func TestDetailDiffIgnoresP4Diff(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fake p4 is a shell script")
	}
	dir := t.TempDir()
	script := "#!/bin/sh\n" +
		"if [ -n \"$P4DIFF\" ]; then echo \"external diff: $P4DIFF\"; sleep 5; exit 0; fi\n" +
		"echo \"builtin line\"\n"
	if err := os.WriteFile(filepath.Join(dir, "p4"), []byte(script), 0755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("P4DIFF", "some-graphical-diff")

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	body, err := (&live{}).Detail(ctx, opened, entry{ID: "//depot/a.txt", Label: "a.txt", Kind: "edit"}, false)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(body, "builtin line") || strings.Contains(body, "external") {
		t.Fatalf("preview = %q, want built-in diff without P4DIFF", body)
	}
}

func TestEnvWithoutP4Diff(t *testing.T) {
	got := envWithoutP4Diff([]string{"PATH=/bin", "P4DIFF=meld", "P4DIFFX=keep", "P4CLIENT=ws"})
	want := []string{"PATH=/bin", "P4DIFFX=keep", "P4CLIENT=ws"}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("envWithoutP4Diff = %v, want %v", got, want)
	}
}
