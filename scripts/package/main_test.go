package main

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"debug/macho"
	"encoding/binary"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeBinary(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o755); err != nil {
		t.Fatal(err)
	}
}

// machO returns a minimal 64-bit Mach-O executable for cpu: a header with no
// load commands, then body.
func machO(cpu macho.Cpu, subCpu uint32, body string) string {
	var out bytes.Buffer
	for _, value := range []uint32{macho.Magic64, uint32(cpu), subCpu, uint32(macho.TypeExec), 0, 0, 0, 0} {
		_ = binary.Write(&out, binary.LittleEndian, value)
	}
	out.WriteString(body)
	return out.String()
}

var (
	intelMac = machO(macho.CpuAmd64, 3, "intel code")
	armMac   = machO(macho.CpuArm64, 0, "apple silicon code")
)

// TestReleaseFilesKeepTheExecutableBit: the macOS release used to be a bare
// binary; downloaded through a browser it lost its executable bit and Finder
// opened it in TextEdit. Inside the archives it is executable.
func TestReleaseFilesKeepTheExecutableBit(t *testing.T) {
	build, dist := t.TempDir(), t.TempDir()
	writeBinary(t, filepath.Join(build, "darwin-amd64", "bento"), intelMac)
	writeBinary(t, filepath.Join(build, "darwin-arm64", "bento"), armMac)
	writeBinary(t, filepath.Join(build, "linux-amd64", "bento"), "linux binary")
	writeBinary(t, filepath.Join(build, "windows-amd64", "bento.exe"), "windows binary")

	if err := run(build, dist); err != nil {
		t.Fatalf("run: %v", err)
	}

	zipped, err := zip.OpenReader(filepath.Join(dist, "bento-macos.zip"))
	if err != nil {
		t.Fatalf("macOS zip: %v", err)
	}
	defer zipped.Close()
	if len(zipped.File) != 1 || zipped.File[0].Name != "bento" {
		t.Fatalf("macOS zip holds %v, want just bento", zipped.File)
	}
	if mode := zipped.File[0].Mode(); mode.Perm() != 0o755 || !mode.IsRegular() {
		t.Errorf("macOS bento has mode %v, want -rwxr-xr-x", mode)
	}

	header, content := readTarGz(t, filepath.Join(dist, "bento-linux-amd64.tar.gz"))
	if header.Name != "bento" || header.Mode != 0o755 || content != "linux binary" {
		t.Errorf("Linux archive holds %s mode %o %q, want bento 755", header.Name, header.Mode, content)
	}

	if exe, err := os.ReadFile(filepath.Join(dist, "bento-windows-amd64.exe")); err != nil || string(exe) != "windows binary" {
		t.Errorf("Windows exe = %q, %v", exe, err)
	}
}

// TestMacReleaseIsOneUniversalBinary: one download for every Mac, so nobody
// has to know which processor theirs has.
func TestMacReleaseIsOneUniversalBinary(t *testing.T) {
	build, dist := t.TempDir(), t.TempDir()
	writeBinary(t, filepath.Join(build, "darwin-amd64", "bento"), intelMac)
	writeBinary(t, filepath.Join(build, "darwin-arm64", "bento"), armMac)
	if err := run(build, dist); err != nil {
		t.Fatalf("run: %v", err)
	}

	zipped, err := zip.OpenReader(filepath.Join(dist, "bento-macos.zip"))
	if err != nil {
		t.Fatal(err)
	}
	defer zipped.Close()
	universal := filepath.Join(t.TempDir(), "bento")
	if err := os.WriteFile(universal, []byte(readZipped(t, zipped.File[0])), 0o755); err != nil {
		t.Fatal(err)
	}

	fat, err := macho.OpenFat(universal)
	if err != nil {
		t.Fatalf("not a universal binary: %v", err)
	}
	defer fat.Close()
	raw, err := os.ReadFile(universal)
	if err != nil {
		t.Fatal(err)
	}
	want := map[macho.Cpu]string{macho.CpuAmd64: intelMac, macho.CpuArm64: armMac}
	if len(fat.Arches) != len(want) {
		t.Fatalf("%d slices, want %d", len(fat.Arches), len(want))
	}
	for _, arch := range fat.Arches {
		if arch.Offset%(1<<14) != 0 || arch.Align != 14 {
			t.Errorf("%v slice at offset %d, align 2^%d: want 16 KiB pages", arch.Cpu, arch.Offset, arch.Align)
		}
		if got := string(raw[arch.Offset : arch.Offset+arch.Size]); got != want[arch.Cpu] {
			t.Errorf("%v slice is not the %v binary byte for byte", arch.Cpu, arch.Cpu)
		}
		delete(want, arch.Cpu)
	}
	if len(want) != 0 {
		t.Errorf("missing slices for %v", want)
	}
	if _, err := os.Stat(filepath.Join(dist, "bento-darwin-arm64.zip")); err == nil {
		t.Error("per-processor macOS zips are published as well; there should be one")
	}
}

func TestMacReleaseNeedsBothProcessors(t *testing.T) {
	build := t.TempDir()
	writeBinary(t, filepath.Join(build, "darwin-arm64", "bento"), armMac)
	if err := run(build, t.TempDir()); err == nil {
		t.Error("a macOS release for Apple silicon only must fail, not ship as bento-macos.zip")
	}
}

func TestNonMachOMacBinaryIsAnError(t *testing.T) {
	build := t.TempDir()
	writeBinary(t, filepath.Join(build, "darwin-amd64", "bento"), "not a binary")
	writeBinary(t, filepath.Join(build, "darwin-arm64", "bento"), armMac)
	if err := run(build, t.TempDir()); err == nil {
		t.Error("packaging something that is not a Mach-O binary must fail")
	}
}

func TestChecksumsCoverEveryReleaseFile(t *testing.T) {
	build, dist := t.TempDir(), t.TempDir()
	writeBinary(t, filepath.Join(build, "linux-arm64", "bento"), "a")
	writeBinary(t, filepath.Join(build, "windows-arm64", "bento.exe"), "b")
	if err := run(build, dist); err != nil {
		t.Fatalf("run: %v", err)
	}

	checksums, err := os.ReadFile(filepath.Join(dist, "checksums.txt"))
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(checksums)), "\n")
	if len(lines) != 2 {
		t.Fatalf("checksums.txt:\n%s", checksums)
	}
	for _, line := range lines {
		sum, name, ok := strings.Cut(line, "  ")
		if !ok {
			t.Fatalf("not in sha256sum format: %q", line)
		}
		want, err := sha256File(filepath.Join(dist, name))
		if err != nil || sum != want {
			t.Errorf("%s: listed %s, file hashes to %s (%v)", name, sum, want, err)
		}
	}
}

func TestEmptyBuildDirectoryIsAnError(t *testing.T) {
	if err := run(t.TempDir(), t.TempDir()); err == nil {
		t.Error("packaging nothing must fail, not publish an empty release")
	}
}

func readZipped(t *testing.T, file *zip.File) string {
	t.Helper()
	reader, err := file.Open()
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	content, err := io.ReadAll(reader)
	if err != nil {
		t.Fatal(err)
	}
	return string(content)
}

func readTarGz(t *testing.T, path string) (*tar.Header, string) {
	t.Helper()
	file, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	decompressed, err := gzip.NewReader(file)
	if err != nil {
		t.Fatal(err)
	}
	archive := tar.NewReader(decompressed)
	header, err := archive.Next()
	if err != nil {
		t.Fatal(err)
	}
	content, err := io.ReadAll(archive)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := archive.Next(); err != io.EOF {
		t.Errorf("the archive holds more than bento (%v)", err)
	}
	return header, string(content)
}
