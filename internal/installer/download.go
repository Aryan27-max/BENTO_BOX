package installer

import (
	"archive/tar"
	"archive/zip"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/hex"
	"fmt"
	"io"
	"mime"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/Aryan27-max/bento-box/internal/command"
)

// Download represents a resolved artefact: where to get it, what it should
// hash to, and what version it claims to be.
type Download struct {
	URL string
	// SHA256 is the vendor-published checksum. When it is present Bento
	// verifies the download and refuses to use a file that does not match.
	SHA256 string
	// SHA512 is the same for vendors that publish SHA-512 instead, such as
	// Microsoft for the .NET SDK.
	SHA512 string
	// Version is what the vendor's metadata says this artefact is, used for
	// the log and for reporting before the tool itself can be run.
	Version string
	// Filename overrides the name derived from the URL.
	Filename string
}

// fetch downloads an artefact over HTTPS into dir and verifies its checksum.
// A download whose checksum does not match is deleted rather than used: a
// corrupted or substituted archive is exactly the thing worth refusing.
func (i *Installer) fetch(ctx context.Context, download Download, dir string) (string, error) {
	if !strings.HasPrefix(download.URL, "https://") {
		return "", fmt.Errorf("refusing to download over an insecure transport: %s", download.URL)
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", fmt.Errorf("creating %s: %w", dir, err)
	}

	name := download.Filename
	if name == "" {
		name = filenameFromURL(download.URL)
	}

	request, err := http.NewRequestWithContext(ctx, http.MethodGet, download.URL, nil)
	if err != nil {
		return "", err
	}
	request.Header.Set("User-Agent", "bento-box")

	response, err := i.httpClient().Do(request)
	if err != nil {
		return "", fmt.Errorf("downloading %s: %w", download.URL, err)
	}
	defer response.Body.Close()

	if response.StatusCode != http.StatusOK {
		return "", fmt.Errorf("downloading %s: server returned %s", download.URL, response.Status)
	}

	if download.Filename == "" && !strings.Contains(name, ".") {
		// A stable link such as VS Code's .../linux-deb-x64/stable names no
		// file. What installs the result cares about the name (apt refuses a
		// file that does not end in .deb), so take the one the server gave.
		if served := servedFilename(response); served != "" {
			name = served
		}
	}
	target := filepath.Join(dir, name)

	file, err := os.Create(target)
	if err != nil {
		return "", fmt.Errorf("creating %s: %w", target, err)
	}

	hasher, hasher512 := sha256.New(), sha512.New()
	written, err := io.Copy(io.MultiWriter(file, hasher, hasher512), response.Body)
	closeErr := file.Close()
	if err != nil {
		os.Remove(target)
		return "", fmt.Errorf("downloading %s: %w", download.URL, err)
	}
	if closeErr != nil {
		os.Remove(target)
		return "", closeErr
	}

	sum := hex.EncodeToString(hasher.Sum(nil))
	if download.SHA256 != "" && !strings.EqualFold(sum, download.SHA256) {
		os.Remove(target)
		return "", fmt.Errorf("checksum mismatch for %s: expected %s, got %s", download.URL, download.SHA256, sum)
	}
	if sum512 := hex.EncodeToString(hasher512.Sum(nil)); download.SHA512 != "" && !strings.EqualFold(sum512, download.SHA512) {
		os.Remove(target)
		return "", fmt.Errorf("checksum mismatch for %s: expected SHA-512 %s, got %s", download.URL, download.SHA512, sum512)
	}

	i.log.Printf("downloaded %s (%d bytes, sha256 %s)", download.URL, written, sum)
	if download.SHA256 == "" && download.SHA512 == "" {
		i.log.Printf("  note: %s publishes no checksum for this artefact", download.URL)
	}
	return target, nil
}

func (i *Installer) httpClient() *http.Client {
	client := &http.Client{Timeout: 30 * time.Minute}
	if i.HTTPClient != nil {
		copied := *i.HTTPClient
		client = &copied
	}
	if client.CheckRedirect == nil {
		client.CheckRedirect = httpsOnlyRedirects
	}
	return client
}

// httpsOnlyRedirects follows redirects only while they stay on HTTPS. Go's
// default follows a link to plain HTTP, where anyone on the network could
// substitute the file, and not every vendor publishes a checksum that would
// catch that.
func httpsOnlyRedirects(request *http.Request, via []*http.Request) error {
	if len(via) >= 10 {
		return fmt.Errorf("stopped after %d redirects", len(via))
	}
	if request.URL.Scheme != "https" {
		return fmt.Errorf("refusing to follow a redirect to an insecure URL: %s", request.URL.Redacted())
	}
	return nil
}

// servedFilename is the name the server gave a download: its
// Content-Disposition filename (GitHub release assets end at an opaque storage
// URL and are named this way), or else the last element of the URL the
// redirects ended at, if that looks like a file name. Both come from the
// network, so they go through safeFilename.
func servedFilename(response *http.Response) string {
	if _, params, err := mime.ParseMediaType(response.Header.Get("Content-Disposition")); err == nil {
		if name := safeFilename(params["filename"]); name != "" {
			return name
		}
	}
	if response.Request != nil && response.Request.URL != nil {
		if name := safeFilename(path.Base(response.Request.URL.Path)); strings.Contains(name, ".") {
			return name
		}
	}
	return ""
}

// safeFilename reduces a name supplied by a server to a plain file name: no
// directories, not hidden, and only characters every filesystem accepts.
func safeFilename(name string) string {
	name = path.Base(strings.ReplaceAll(name, `\`, "/"))
	if name == "." || name == "/" || strings.HasPrefix(name, ".") || len(name) > 200 {
		return ""
	}
	return strings.Map(func(r rune) rune {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', strings.ContainsRune("._+-", r):
			return r
		default:
			return '_'
		}
	}, name)
}

func filenameFromURL(url string) string {
	trimmed := url
	if index := strings.IndexAny(trimmed, "?#"); index >= 0 {
		trimmed = trimmed[:index]
	}
	if index := strings.LastIndex(trimmed, "/"); index >= 0 && index < len(trimmed)-1 {
		return trimmed[index+1:]
	}
	return "download"
}

// extract unpacks an archive into dir and returns the directory that actually
// holds the payload. Vendors ship archives with a single top-level directory
// (go/, node-v22.14.0-linux-x64/, flutter/), so the useful root is one level
// down; collapsing it here keeps PATH entries predictable.
func (i *Installer) extract(ctx context.Context, archivePath, dir string) (string, error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", fmt.Errorf("creating %s: %w", dir, err)
	}

	var err error
	switch {
	case strings.HasSuffix(archivePath, ".zip"):
		err = extractZip(archivePath, dir)
	case strings.HasSuffix(archivePath, ".tar.gz"), strings.HasSuffix(archivePath, ".tgz"):
		err = extractTarGz(archivePath, dir)
	case strings.HasSuffix(archivePath, ".tar.xz"), strings.HasSuffix(archivePath, ".tar.zst"):
		// Go has no xz or zstd decompressor in its standard library, and
		// pulling one in for a handful of archives is not worth the
		// dependency. GNU tar and bsdtar both recognise the compression from
		// the file itself.
		err = i.extractWithTar(ctx, archivePath, dir)
	default:
		return "", fmt.Errorf("unsupported archive format: %s", filepath.Base(archivePath))
	}
	if err != nil {
		return "", err
	}

	return collapseSingleRoot(dir), nil
}

func (i *Installer) extractWithTar(ctx context.Context, archivePath, dir string) error {
	if !command.Available(i.Runner, "tar") {
		return fmt.Errorf("extracting %s needs tar, which is not installed", filepath.Base(archivePath))
	}
	result, err := i.Runner.Run(ctx, command.Spec{
		Name: "tar", Args: []string{"-xf", archivePath, "-C", dir},
	})
	if err != nil {
		return err
	}
	if !result.Success() {
		message := strings.TrimSpace(result.Stderr)
		if strings.HasSuffix(archivePath, ".tar.zst") && strings.Contains(strings.ToLower(message), "zstd") {
			message += " (install the zstd package and run Bento again)"
		}
		return fmt.Errorf("tar exited with code %d: %s", result.ExitCode, message)
	}
	// tar was trusted to unpack, not to police what it unpacked.
	return checkContained(dir)
}

// checkContained walks an extracted tree and refuses any symlink that points
// outside it, which an archive unpacked by an external tar could contain.
func checkContained(dir string) error {
	return filepath.WalkDir(dir, func(path string, entry os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.Type()&os.ModeSymlink == 0 {
			return nil
		}
		target, err := os.Readlink(path)
		if err != nil {
			return err
		}
		relative, err := filepath.Rel(dir, path)
		if err != nil {
			return err
		}
		if err := checkLinkTarget(dir, relative, target); err != nil {
			os.Remove(path)
			return err
		}
		return nil
	})
}

// collapseSingleRoot returns the inner directory when an archive unpacked to
// exactly one directory and nothing else.
func collapseSingleRoot(dir string) string {
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 1 || !entries[0].IsDir() {
		return dir
	}
	return filepath.Join(dir, entries[0].Name())
}

func extractZip(archivePath, dir string) error {
	reader, err := zip.OpenReader(archivePath)
	if err != nil {
		return fmt.Errorf("opening %s: %w", filepath.Base(archivePath), err)
	}
	defer reader.Close()

	for _, entry := range reader.File {
		target, err := safeJoin(dir, entry.Name)
		if err != nil {
			return err
		}

		if entry.FileInfo().IsDir() {
			if err := os.MkdirAll(target, 0o755); err != nil {
				return err
			}
			continue
		}
		if err := ensureParent(dir, target); err != nil {
			return err
		}

		source, err := entry.Open()
		if err != nil {
			return err
		}
		if entry.Mode()&os.ModeSymlink != 0 {
			// A zip stores a symlink as a small file holding its target.
			// macOS frameworks — Flutter's among them — depend on these
			// being real links, not text files.
			err = writeSymlink(dir, entry.Name, target, io.LimitReader(source, 4096))
		} else {
			err = writeFile(target, source, entry.Mode())
		}
		source.Close()
		if err != nil {
			return err
		}
	}
	return nil
}

// writeSymlink creates a link read from an archive, provided it stays inside
// the extraction directory.
func writeSymlink(dir, name, target string, linkSource io.Reader) error {
	raw, err := io.ReadAll(linkSource)
	if err != nil {
		return err
	}
	link := string(raw)
	if err := checkLinkTarget(dir, name, link); err != nil {
		return err
	}
	os.Remove(target)
	if err := os.Symlink(link, target); err != nil && runtime.GOOS != "windows" {
		return err
	}
	// Windows needs a privilege to create symlinks; a missing link is not
	// worth aborting a whole toolchain install over.
	return nil
}

// checkLinkTarget refuses a symlink that would point outside the extraction
// directory. Without this, an archive could plant "lib -> /home/you" and a
// later entry "lib/.bashrc" would be written straight through it.
func checkLinkTarget(dir, name, link string) error {
	if link == "" {
		return fmt.Errorf("archive entry %q is a symlink with no target", name)
	}
	if filepath.IsAbs(link) || strings.HasPrefix(link, "/") || strings.HasPrefix(link, `\`) {
		return fmt.Errorf("archive entry %q links outside the extraction directory (%s)", name, link)
	}
	resolved := filepath.Join(filepath.Dir(filepath.Join(dir, filepath.FromSlash(name))), filepath.FromSlash(link))
	relative, err := filepath.Rel(dir, resolved)
	if err != nil || relative == ".." || strings.HasPrefix(relative, ".."+string(filepath.Separator)) {
		return fmt.Errorf("archive entry %q links outside the extraction directory (%s)", name, link)
	}
	return nil
}

// ensureParent creates the directory an entry is written into and confirms
// that, once symlinks are followed, it is still inside the extraction
// directory. A lexical check of the entry's name is not enough when an
// earlier entry in the same archive was a symlink.
func ensureParent(dir, target string) error {
	parent := filepath.Dir(target)
	if err := os.MkdirAll(parent, 0o755); err != nil {
		return err
	}
	realDir, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return err
	}
	realParent, err := filepath.EvalSymlinks(parent)
	if err != nil {
		return err
	}
	relative, err := filepath.Rel(realDir, realParent)
	if err != nil || relative == ".." || strings.HasPrefix(relative, ".."+string(filepath.Separator)) {
		return fmt.Errorf("archive entry %s would be written outside the extraction directory", target)
	}
	return nil
}

func extractTarGz(archivePath, dir string) error {
	file, err := os.Open(archivePath)
	if err != nil {
		return fmt.Errorf("opening %s: %w", filepath.Base(archivePath), err)
	}
	defer file.Close()

	gzipReader, err := gzip.NewReader(file)
	if err != nil {
		return fmt.Errorf("reading %s: %w", filepath.Base(archivePath), err)
	}
	defer gzipReader.Close()

	reader := tar.NewReader(gzipReader)
	for {
		header, err := reader.Next()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return fmt.Errorf("reading %s: %w", filepath.Base(archivePath), err)
		}

		target, err := safeJoin(dir, header.Name)
		if err != nil {
			return err
		}

		switch header.Typeflag {
		case tar.TypeDir:
			if err := os.MkdirAll(target, 0o755); err != nil {
				return err
			}
		case tar.TypeReg:
			if err := ensureParent(dir, target); err != nil {
				return err
			}
			if err := writeFile(target, reader, os.FileMode(header.Mode)); err != nil {
				return err
			}
		case tar.TypeSymlink:
			if err := ensureParent(dir, target); err != nil {
				return err
			}
			// A pre-existing link would make the archive fail to unpack on a
			// re-run, which has to stay idempotent; writeSymlink replaces it.
			if err := writeSymlink(dir, header.Name, target, strings.NewReader(header.Linkname)); err != nil {
				return err
			}
		}
	}
}

// safeJoin refuses archive entries that would escape the extraction directory.
// A "../../.bashrc" entry in a downloaded archive is a path traversal attack,
// and Bento unpacks archives into the user's home.
func safeJoin(dir, name string) (string, error) {
	cleaned := filepath.Clean(filepath.FromSlash(name))
	if filepath.IsAbs(cleaned) || strings.HasPrefix(cleaned, ".."+string(filepath.Separator)) || cleaned == ".." {
		return "", fmt.Errorf("archive entry %q would escape the extraction directory", name)
	}
	target := filepath.Join(dir, cleaned)

	relative, err := filepath.Rel(dir, target)
	if err != nil || strings.HasPrefix(relative, "..") {
		return "", fmt.Errorf("archive entry %q would escape the extraction directory", name)
	}
	return target, nil
}

func writeFile(path string, source io.Reader, mode os.FileMode) error {
	if mode == 0 {
		mode = 0o644
	}
	// A symlink already at this path, planted by an earlier entry, must be
	// replaced rather than written through.
	if info, err := os.Lstat(path); err == nil && info.Mode()&os.ModeSymlink != 0 {
		if err := os.Remove(path); err != nil {
			return err
		}
	}
	file, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, mode.Perm())
	if err != nil {
		return err
	}
	if _, err := io.Copy(file, source); err != nil {
		file.Close()
		return err
	}
	return file.Close()
}

// fetchChecksum reads a vendor checksum file and returns the SHA-256 or
// SHA-512 for filename; the length of the hash says which it is. Two layouts
// are understood: the sha256sum layout, one "<hash>  <name>" line per
// artefact (Ollama's sha256sum.txt, Node's SHASUMS256.txt), and a file
// holding a single hash for a single artefact (rustup's rustup-init.sha256,
// Gradle's .zip.sha256, the .NET SDK's .tar.gz.sha512).
func (i *Installer) fetchChecksum(ctx context.Context, url, filename string) (string, error) {
	if !strings.HasPrefix(url, "https://") {
		return "", fmt.Errorf("refusing to fetch a checksum over an insecure transport: %s", url)
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return "", err
	}
	request.Header.Set("User-Agent", "bento-box")

	response, err := i.httpClient().Do(request)
	if err != nil {
		return "", fmt.Errorf("fetching %s: %w", url, err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return "", fmt.Errorf("fetching %s: server returned %s", url, response.Status)
	}

	// A checksum file is a few lines; anything large is not one.
	body, err := io.ReadAll(io.LimitReader(response.Body, 1<<20))
	if err != nil {
		return "", fmt.Errorf("reading %s: %w", url, err)
	}
	return parseChecksumFile(string(body), filename)
}

// parseChecksumFile finds the SHA-256 or SHA-512 for filename in the contents
// of a checksum file.
func parseChecksumFile(content, filename string) (string, error) {
	var lines [][]string
	for _, line := range strings.Split(content, "\n") {
		if fields := strings.Fields(line); len(fields) > 0 {
			lines = append(lines, fields)
		}
	}

	for _, fields := range lines {
		if len(fields) < 2 || !isChecksum(fields[0]) {
			continue
		}
		name := strings.TrimPrefix(fields[len(fields)-1], "*")
		name = strings.TrimPrefix(name, "./")
		if name == filename || filepath.Base(name) == filename {
			return strings.ToLower(fields[0]), nil
		}
	}

	// A single-artefact file: one hash, optionally followed by a name.
	if len(lines) == 1 && isChecksum(lines[0][0]) {
		return strings.ToLower(lines[0][0]), nil
	}
	return "", fmt.Errorf("the checksum file lists no checksum for %s", filename)
}

// isChecksum reports whether value is a hex SHA-256 or SHA-512.
func isChecksum(value string) bool {
	if len(value) != sha256.Size*2 && len(value) != sha512.Size*2 {
		return false
	}
	_, err := hex.DecodeString(value)
	return err == nil
}
