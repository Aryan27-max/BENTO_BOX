// Command package turns the binaries the build-release scripts compile into
// the files a release publishes:
//
//   - macOS: bento-macos.zip holding an executable "bento" that is a
//     universal binary, so one download runs natively on Apple silicon and
//     Intel Macs alike. A browser drops the executable bit from a lone file it
//     downloads, and Finder then opens the binary in TextEdit. A zip keeps the
//     bit, so the unpacked bento opens in Terminal and runs when
//     double-clicked.
//   - Linux: bento-linux-<arch>.tar.gz, for the same reason.
//   - Windows: bento-windows-<arch>.exe as it is; Windows runs a file by its
//     extension.
//   - checksums.txt: the SHA-256 of each of those files, in the format
//     sha256sum -c reads.
//
// Usage:
//
//	go run ./scripts/package <build-dir> <dist-dir>
//
// build-dir holds one directory per target, named <goos>-<goarch>, each with
// the bento (or bento.exe) built for it; macOS needs both darwin-amd64 and
// darwin-arm64. Archives and the universal binary are written in Go rather
// than with zip, tar and lipo so that the result is the same whichever
// machine builds the release.
package main

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"debug/macho"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

func main() {
	if len(os.Args) != 3 {
		fmt.Fprintln(os.Stderr, "usage: go run ./scripts/package <build-dir> <dist-dir>")
		os.Exit(2)
	}
	if err := run(os.Args[1], os.Args[2]); err != nil {
		fmt.Fprintln(os.Stderr, "package:", err)
		os.Exit(1)
	}
}

func run(buildDir, distDir string) error {
	entries, err := os.ReadDir(buildDir)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(distDir, 0o755); err != nil {
		return err
	}

	var published, macs []string
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		goos, goarch, ok := strings.Cut(entry.Name(), "-")
		if !ok {
			return fmt.Errorf("%s is not named <goos>-<goarch>", entry.Name())
		}
		dir := filepath.Join(buildDir, entry.Name())
		base := "bento-" + goos + "-" + goarch
		var name string
		switch goos {
		case "darwin":
			macs = append(macs, filepath.Join(dir, "bento"))
			continue
		case "windows":
			name = base + ".exe"
			err = copyFile(filepath.Join(dir, "bento.exe"), filepath.Join(distDir, name))
		default:
			name = base + ".tar.gz"
			err = writeTarGz(filepath.Join(dir, "bento"), filepath.Join(distDir, name))
		}
		if err != nil {
			return fmt.Errorf("%s/%s: %w", goos, goarch, err)
		}
		published = append(published, name)
	}

	if len(macs) > 0 {
		if len(macs) != 2 {
			return errors.New("macOS needs darwin-amd64 and darwin-arm64 for one universal binary")
		}
		universal := filepath.Join(buildDir, "bento-universal")
		if err := writeUniversal(universal, macs...); err != nil {
			return fmt.Errorf("darwin: %w", err)
		}
		if err := writeZip(universal, filepath.Join(distDir, "bento-macos.zip")); err != nil {
			return fmt.Errorf("darwin: %w", err)
		}
		published = append(published, "bento-macos.zip")
	}

	if len(published) == 0 {
		return errors.New("no binaries found in " + buildDir)
	}
	return writeChecksums(distDir, published)
}

// writeUniversal joins Mach-O binaries built for different processors into
// one universal ("fat") binary, as lipo -create does: a big-endian header
// listing each processor's slice, then the slices, each page-aligned. Every
// slice keeps the code signature the Go linker gave it.
func writeUniversal(target string, binaries ...string) error {
	const (
		fatMagic   = 0xcafebabe
		alignShift = 14 // 16 KiB, the page size of Apple silicon; enough for Intel's 4 KiB
	)
	type slice struct {
		data   []byte
		cpu    macho.Cpu
		subCpu uint32
	}
	slices := make([]slice, 0, len(binaries))
	for _, path := range binaries {
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		file, err := macho.NewFile(bytes.NewReader(data))
		if err != nil {
			return fmt.Errorf("%s is not a Mach-O binary: %w", path, err)
		}
		for _, other := range slices {
			if other.cpu == file.Cpu {
				return fmt.Errorf("two binaries for %v", file.Cpu)
			}
		}
		slices = append(slices, slice{data: data, cpu: file.Cpu, subCpu: file.SubCpu})
	}

	align := func(offset int) int { return (offset + 1<<alignShift - 1) &^ (1<<alignShift - 1) }
	var out bytes.Buffer
	write := func(values ...uint32) {
		for _, value := range values {
			_ = binary.Write(&out, binary.BigEndian, value)
		}
	}
	write(fatMagic, uint32(len(slices)))
	offset := align(8 + 20*len(slices))
	for _, s := range slices {
		write(uint32(s.cpu), s.subCpu, uint32(offset), uint32(len(s.data)), alignShift)
		offset = align(offset + len(s.data))
	}
	for _, s := range slices {
		out.Write(make([]byte, align(out.Len())-out.Len()))
		out.Write(s.data)
	}
	return os.WriteFile(target, out.Bytes(), 0o755)
}

func copyFile(from, to string) error {
	in, err := os.Open(from)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.Create(to)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}

// writeZip stores the binary as "bento" with Unix permissions 0755, which
// macOS's Archive Utility and unzip both restore.
func writeZip(binary, target string) error {
	in, info, err := openBinary(binary)
	if err != nil {
		return err
	}
	defer in.Close()

	out, err := os.Create(target)
	if err != nil {
		return err
	}
	archive := zip.NewWriter(out)
	header := &zip.FileHeader{Name: "bento", Method: zip.Deflate, Modified: info.ModTime()}
	header.SetMode(0o755)
	writer, err := archive.CreateHeader(header)
	if err == nil {
		_, err = io.Copy(writer, in)
	}
	if err == nil {
		err = archive.Close()
	}
	if closeErr := out.Close(); err == nil {
		err = closeErr
	}
	return err
}

// writeTarGz stores the binary as "bento" with permissions 0755.
func writeTarGz(binary, target string) error {
	in, info, err := openBinary(binary)
	if err != nil {
		return err
	}
	defer in.Close()

	out, err := os.Create(target)
	if err != nil {
		return err
	}
	compressed := gzip.NewWriter(out)
	archive := tar.NewWriter(compressed)
	err = archive.WriteHeader(&tar.Header{
		Typeflag: tar.TypeReg, Name: "bento", Mode: 0o755,
		Size: info.Size(), ModTime: info.ModTime(), Format: tar.FormatUSTAR,
	})
	if err == nil {
		_, err = io.Copy(archive, in)
	}
	if err == nil {
		err = archive.Close()
	}
	if err == nil {
		err = compressed.Close()
	}
	if closeErr := out.Close(); err == nil {
		err = closeErr
	}
	return err
}

func openBinary(path string) (*os.File, os.FileInfo, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, nil, err
	}
	info, err := file.Stat()
	if err != nil {
		file.Close()
		return nil, nil, err
	}
	return file, info, nil
}

func writeChecksums(distDir string, names []string) error {
	sort.Strings(names)
	var lines strings.Builder
	for _, name := range names {
		sum, err := sha256File(filepath.Join(distDir, name))
		if err != nil {
			return err
		}
		fmt.Fprintf(&lines, "%s  %s\n", sum, name)
	}
	return os.WriteFile(filepath.Join(distDir, "checksums.txt"), []byte(lines.String()), 0o644)
}

func sha256File(path string) (string, error) {
	file, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer file.Close()
	hash := sha256.New()
	if _, err := io.Copy(hash, file); err != nil {
		return "", err
	}
	return hex.EncodeToString(hash.Sum(nil)), nil
}
