package addon

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"encoding/json"
	"io"
	"os"
	"strings"
	"testing"
	"testing/fstest"
)

func TestBuildUIBundleDeterministic(t *testing.T) {
	tar1, hash1, err := BuildUIBundle()
	if err != nil {
		t.Fatalf("BuildUIBundle 1: %v", err)
	}
	tar2, hash2, err := BuildUIBundle()
	if err != nil {
		t.Fatalf("BuildUIBundle 2: %v", err)
	}
	if hash1 != hash2 || !bytes.Equal(tar1, tar2) {
		t.Fatalf("bundle is not deterministic: %s vs %s", hash1, hash2)
	}
	if !strings.HasPrefix(hash1, "sha256:") || len(hash1) != len("sha256:")+64 {
		t.Fatalf("unexpected hash format: %q", hash1)
	}
	if len(tar1) < 2 || tar1[0] != 0x1f || tar1[1] != 0x8b {
		t.Fatalf("expected gzip magic header, got %x", tar1[:min(4, len(tar1))])
	}
	gz, err := gzip.NewReader(bytes.NewReader(tar1))
	if err != nil {
		t.Fatalf("gzip reader: %v", err)
	}
	defer func() { _ = gz.Close() }()
	tr := tar.NewReader(gz)
	foundIndex := false
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatalf("tar next: %v", err)
		}
		if hdr.Typeflag != tar.TypeReg {
			t.Fatalf("non-regular entry %q type %v", hdr.Name, hdr.Typeflag)
		}
		if hdr.Format != tar.FormatUSTAR {
			t.Fatalf("entry %q format = %v, want USTAR", hdr.Name, hdr.Format)
		}
		if hdr.Name == "index.html" {
			foundIndex = true
		}
	}
	if !foundIndex {
		t.Fatal("index.html missing from UI bundle tar.gz")
	}
}

func TestBuildTarFromFSRejectsBadPath(t *testing.T) {
	fsys := fstest.MapFS{
		"bad name.js": &fstest.MapFile{Data: []byte("x")},
	}
	if _, _, err := BuildTarFromFS(fsys); err == nil {
		t.Fatal("expected error for space in filename")
	}
}

func TestManifestV3ComplianceAndBundleHashMatch(t *testing.T) {
	raw, err := os.ReadFile("../../mikan.addon.json")
	if err != nil {
		t.Fatalf("read mikan.addon.json: %v", err)
	}
	if len(raw) > 64<<10 {
		t.Fatalf("mikan.addon.json exceeds 64 KiB (%d bytes)", len(raw))
	}
	var mf struct {
		Manifest    int               `json:"manifest"`
		Ref         string            `json:"ref"`
		Version     string            `json:"version"`
		Name        map[string]string `json:"name"`
		Description map[string]string `json:"description"`
		Homepage    string            `json:"homepage"`
		Source      struct {
			Repo   string `json:"repo"`
			Commit string `json:"commit"`
		} `json:"source"`
		Publisher struct {
			NS  string `json:"ns"`
			Key string `json:"key"`
		} `json:"publisher"`
		Engines struct {
			AddonAPI string `json:"addon-api"`
		} `json:"engines"`
		Runtime struct {
			Type   string  `json:"type"`
			Image  string  `json:"image"`
			Digest string  `json:"digest"`
			MemMB  int     `json:"mem_mb"`
			CPUs   float64 `json:"cpus"`
		} `json:"runtime"`
		Permissions []json.RawMessage `json:"permissions"`
		Settings    json.RawMessage   `json:"settings"`
		Contributes struct {
			Bot struct {
				Holder bool `json:"holder"`
			} `json:"bot"`
			Events struct {
				Subscribe []string `json:"subscribe"`
			} `json:"events"`
			UI struct {
				Bundle string `json:"bundle"`
				Pages  []struct {
					ID    string            `json:"id"`
					Title map[string]string `json:"title"`
					Nav   bool              `json:"nav"`
				} `json:"pages"`
			} `json:"ui"`
		} `json:"contributes"`
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&mf); err != nil {
		t.Fatalf("strict decode mikan.addon.json: %v", err)
	}
	if mf.Manifest != 3 {
		t.Fatalf("manifest = %d, want 3", mf.Manifest)
	}
	if !strings.HasPrefix(mf.Ref, mf.Publisher.NS+"/") {
		t.Fatalf("ref %q must start with publisher.ns %q/", mf.Ref, mf.Publisher.NS)
	}
	if mf.Runtime.Type != "container" || mf.Runtime.MemMB < 64 || mf.Runtime.MemMB > 512 {
		t.Fatalf("invalid runtime: %+v", mf.Runtime)
	}
	if !mf.Contributes.Bot.Holder || len(mf.Contributes.UI.Pages) == 0 {
		t.Fatalf("invalid contributes: %+v", mf.Contributes)
	}
	_, wantHash, err := BuildUIBundle()
	if err != nil {
		t.Fatalf("BuildUIBundle: %v", err)
	}
	if mf.Contributes.UI.Bundle != wantHash {
		t.Fatalf("mikan.addon.json contributes.ui.bundle = %q, want %q", mf.Contributes.UI.Bundle, wantHash)
	}
}
