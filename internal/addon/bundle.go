package addon

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io/fs"
	"regexp"
	"slices"
	"strings"
)

var validBundleSeg = regexp.MustCompile(`^[A-Za-z0-9._-]+$`)

// BuildUIBundle packs the embedded UI assets into a deterministic gzipped ustar tar
// archive conforming to Mikan v3 uibundle rules (regular files only, [A-Za-z0-9._-]
// path segments, <= 1000 files, <= 16 MiB compressed, <= 32 MiB unpacked) and returns
// the gzipped tar bytes and their "sha256:<hex>".
func BuildUIBundle() ([]byte, string, error) {
	sub, err := fs.Sub(uiFiles, "ui")
	if err != nil {
		return nil, "", err
	}
	return BuildTarFromFS(sub)
}

// BuildTarFromFS creates a deterministic gzipped ustar tar archive from fsys and
// returns (tarGzBytes, "sha256:<hex>", err).
func BuildTarFromFS(fsys fs.FS) ([]byte, string, error) {
	var paths []string
	err := fs.WalkDir(fsys, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		if err := validateBundlePath(p); err != nil {
			return err
		}
		paths = append(paths, p)
		return nil
	})
	if err != nil {
		return nil, "", err
	}
	if len(paths) > 1000 {
		return nil, "", fmt.Errorf("ui bundle has %d files, max 1000", len(paths))
	}
	slices.Sort(paths)

	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	var totalUnpacked int64
	for _, p := range paths {
		data, err := fs.ReadFile(fsys, p)
		if err != nil {
			return nil, "", err
		}
		totalUnpacked += int64(len(data))
		if totalUnpacked > 32<<20 {
			return nil, "", fmt.Errorf("ui bundle unpacked size exceeds 32 MiB")
		}
		hdr := &tar.Header{
			Typeflag: tar.TypeReg,
			Name:     p,
			Size:     int64(len(data)),
			Mode:     0o644,
			Format:   tar.FormatUSTAR,
		}
		if err := tw.WriteHeader(hdr); err != nil {
			return nil, "", err
		}
		if _, err := tw.Write(data); err != nil {
			return nil, "", err
		}
	}
	if err := tw.Close(); err != nil {
		return nil, "", err
	}
	if err := gz.Close(); err != nil {
		return nil, "", err
	}
	out := buf.Bytes()
	if len(out) > 16<<20 {
		return nil, "", fmt.Errorf("ui bundle tar.gz exceeds 16 MiB (%d bytes)", len(out))
	}
	sum := sha256.Sum256(out)
	return out, "sha256:" + hex.EncodeToString(sum[:]), nil
}

func validateBundlePath(p string) error {
	if p == "" || strings.HasPrefix(p, "/") || strings.Contains(p, "\\") {
		return fmt.Errorf("invalid bundle path %q", p)
	}
	for _, seg := range strings.Split(p, "/") {
		if seg == "" || seg == "." || seg == ".." || !validBundleSeg.MatchString(seg) {
			return fmt.Errorf("invalid bundle path segment %q in %q", seg, p)
		}
	}
	return nil
}
