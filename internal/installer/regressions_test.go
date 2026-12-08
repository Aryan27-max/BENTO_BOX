package installer

// Regression tests for failures that only showed up on real machines: each
// one names the situation that broke and asserts the behaviour that fixes it.

import (
	"archive/tar"
	"archive/zip"
	"compress/gzip"
	"context"
	"crypto/sha512"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/Aryan27-max/bento-box/internal/catalog"
	"github.com/Aryan27-max/bento-box/internal/dependency"
	"github.com/Aryan27-max/bento-box/internal/environment"
	"github.com/Aryan27-max/bento-box/internal/paths"
	"github.com/Aryan27-max/bento-box/internal/pkgmanager"
	"github.com/Aryan27-max/bento-box/internal/verifier"
)

// TestPostInstallHookFindsTheToolItJustInstalled is the rustup case:
// rustup-init installs into ~/.cargo/bin, which is not on PATH, and the
// post-install hook then runs `rustup component add`. The hook used to run
// before the environment was configured, so it could never find rustup and
// Rust failed on every fresh Linux and macOS machine.
func TestPostInstallHookFindsTheToolItJustInstalled(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses Unix executable names")
	}
	h := newHarness(t, `[{
		"name":"rust","display_name":"Rust","category":"LANGUAGE","profiles":["web"],"required":true,
		"verify":{"command":"rustc","args":["--version"]},
		"path_entries":[{"path":"${HOME}/.cargo/bin"}],
		"platforms":{"linux":{"install":[{"method":"package_manager","manager":"apt","packages":["rustup"],
			"post_install":[["rustup","component","add","clippy"]]}]}}
	}]`, "apt")

	cargoBin := filepath.Join(h.home, ".cargo", "bin")
	h.installer.Registry.Register(&switchingManager{fakeManager: h.managers["apt"], onInstall: func() {
		for _, tool := range []string{"rustup", "rustc"} {
			writeExecutable(t, filepath.Join(cargoBin, tool))
		}
		h.runner.RespondOK(filepath.Join(cargoBin, "rustup")+" component add", "")
		h.runner.RespondOK(filepath.Join(cargoBin, "rustc")+" --version", "rustc 1.80.0 (051478957 2024-07-21)")
	}})

	outcome, _ := outcomeFor(h.run(t), "rust")
	if outcome.Status != dependency.StatusInstalled {
		t.Fatalf("status = %s (%v), want INSTALLED", outcome.Status, outcome.Errors)
	}
	if !h.runner.Ran(filepath.Join(cargoBin, "rustup") + " component add clippy") {
		t.Errorf("the post-install hook never ran; invocations: %v", h.runner.Invocations())
	}
}

// TestInterruptedRunStartsNothingNew: after Ctrl+C nothing further is
// installed, and what was not attempted says so instead of failing.
func TestInterruptedRunStartsNothingNew(t *testing.T) {
	h := newHarness(t, simpleTool, "apt")
	plan := h.plan(t)

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	outcomes := h.installer.Execute(ctx, plan)

	outcome, _ := outcomeFor(outcomes, "widget")
	if outcome.Status != dependency.StatusSkipped || !strings.Contains(outcome.Reason, "interrupted") {
		t.Errorf("outcome = %s %q, want SKIPPED because of the interruption", outcome.Status, outcome.Reason)
	}
	if len(h.managers["apt"].calls) != 0 {
		t.Errorf("nothing may be installed after an interruption: %v", h.managers["apt"].calls)
	}
}

// TestDeferredCommandIsNotAFailure: `xcode-select --install` opens a dialog
// and returns at once, so the tools are not there yet when Bento checks.
func TestDeferredCommandIsNotAFailure(t *testing.T) {
	h := newHarness(t, `[{
		"name":"clt","display_name":"Command Line Tools","category":"DEVELOPMENT_TOOL","profiles":["web"],
		"verify":{"command":"clang","args":["--version"]},
		"platforms":{"linux":{"install":[{"method":"command","command":["xcode-select","--install"],
			"deferred":true,"reason":"finish the installer, then run Bento again"}]}}
	}]`)
	h.runner.AddPath("xcode-select", "/usr/bin/xcode-select")
	h.runner.RespondOK("/usr/bin/xcode-select --install", "")

	outcome, _ := outcomeFor(h.run(t), "clt")
	if outcome.Status != dependency.StatusSkipped {
		t.Fatalf("status = %s (%v), want SKIPPED", outcome.Status, outcome.Errors)
	}
	if !strings.Contains(outcome.Reason, "run Bento again") {
		t.Errorf("reason = %q, want the catalog's guidance", outcome.Reason)
	}
}

// TestSecondRunFindsWhatTheFirstRunInstalled: a toolchain unpacked into
// ~/.bento/opt by an earlier run is on PATH in new terminals but not in the
// one Bento was started from. It must be kept, not downloaded again.
func TestSecondRunFindsWhatTheFirstRunInstalled(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses Unix executable names")
	}
	home := t.TempDir()
	bin := filepath.Join(paths.OptDir(home), "widget", "bin")
	writeExecutable(t, filepath.Join(bin, "widget"))
	state, _ := json.Marshal(environment.State{Variables: map[string]string{}, Path: []string{bin}})
	if err := os.MkdirAll(paths.Home(home), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(paths.Home(home), "environment.json"), state, 0o644); err != nil {
		t.Fatal(err)
	}

	h := newHarness(t, simpleTool, "apt")
	h.installer.Home = home
	h.installer.Environment = environment.New("linux", home, filepath.Join(home, ".bashrc"), "bash", false)
	h.installer.Verifier.Home = home
	h.installer.refreshVerifierPath()
	h.runner.RespondOK(filepath.Join(bin, "widget")+" --version", "widget 3.2.1")

	plan := h.plan(t)
	if len(plan.ToInstall()) != 0 {
		t.Fatalf("the second run wants to reinstall %d dependencies", len(plan.ToInstall()))
	}
}

// TestBentoDirectoriesWinOnUnix: the shell block prepends Bento's
// directories, so verification has to check them first too. Otherwise the
// years-old Node.js from apt is verified instead of the LTS Bento unpacked,
// and the install is reported as below the minimum version.
func TestBentoDirectoriesWinOnUnix(t *testing.T) {
	// The verifier joins directories with this machine's separator, so the
	// test does too: on a Windows runner the path is \bento\widget\bin.
	bentoBin := filepath.FromSlash("/bento/widget/bin")
	bentoWidget := filepath.Join(bentoBin, "widget")

	h := newHarness(t, simpleTool, "apt")
	h.runner.AddPath("widget", "/usr/bin/widget")
	h.runner.RespondOK("/usr/bin/widget --version", "widget 1.0.0")
	h.runner.RespondOK(bentoWidget+" --version", "widget 9.0.0")

	check := h.installer.Verifier
	check.ExtraPath = []string{bentoBin}
	check.Exists = func(path string) bool { return path == bentoWidget }

	spec, _ := h.catalog.Lookup("widget")
	if got := check.Verify(context.Background(), spec).VersionString(); got != "9.0.0" {
		t.Errorf("verified version %q, want Bento's 9.0.0", got)
	}

	// On Windows the user environment appends Bento's directories, so the
	// inherited PATH wins there, as it will in a new terminal.
	windows := verifier.New(h.runner, "windows", h.home)
	windows.ExtraPath = check.ExtraPath
	windows.Exists = check.Exists
	if got := windows.Verify(context.Background(), spec).VersionString(); got != "1.0.0" {
		t.Errorf("verified version %q on Windows, want the PATH's 1.0.0", got)
	}
}

func TestWingetAlreadyInstalledIsLeftToTheVerifier(t *testing.T) {
	for _, output := range []string{
		"Found an existing package already installed. Trying to upgrade the installed package...\nNo available upgrade found.",
		"No newer package versions are available from the configured sources.",
	} {
		if !isAlreadyInstalled("winget", output) {
			t.Errorf("not recognised as already installed: %q", output)
		}
	}
	if isAlreadyInstalled("apt", "Found an existing package already installed") {
		t.Error("only winget reports this way")
	}
	if isAlreadyInstalled("winget", "Installer failed with exit code: 1603") {
		t.Error("a real failure must stay a failure")
	}
}

// --- checksums ------------------------------------------------------------

func TestParseChecksumFile(t *testing.T) {
	const hash = "cd138f8e33433ad7d5c227859e7dc04f6333e69fb1ad1729da5d972602064d7b"
	cases := []struct{ name, content, file, want string }{
		{"sha256sum layout", "1111111111111111111111111111111111111111111111111111111111111111  ./other.tar.zst\n" + hash + "  ./ollama-linux-amd64.tar.zst\n", "ollama-linux-amd64.tar.zst", hash},
		{"binary marker", hash + " *rustup-init\n", "rustup-init", hash},
		{"single hash", hash + "\n", "gradle-9.0-bin.zip", hash},
		{"upper case", strings.ToUpper(hash) + "  tool.zip", "tool.zip", hash},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := parseChecksumFile(tc.content, tc.file)
			if err != nil {
				t.Fatalf("parseChecksumFile: %v", err)
			}
			if got != tc.want {
				t.Errorf("got %s, want %s", got, tc.want)
			}
		})
	}

	if _, err := parseChecksumFile("1111111111111111111111111111111111111111111111111111111111111111  a.zip\n2222222222222222222222222222222222222222222222222222222222222222  b.zip\n", "c.zip"); err == nil {
		t.Error("a file that does not list the artefact must be an error")
	}
	if _, err := parseChecksumFile("<html>not found</html>", "c.zip"); err == nil {
		t.Error("an HTML error page must not be accepted as a checksum")
	}
}

// TestChecksumURLIsEnforced: when the catalog says a vendor publishes a
// checksum, a download that cannot be checked against it is refused.
func TestChecksumURLIsEnforced(t *testing.T) {
	payload := []byte("rustup-init binary")
	var serveChecksum string
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, ".sha256"):
			if serveChecksum == "" {
				http.NotFound(w, r)
				return
			}
			w.Write([]byte(serveChecksum + " *rustup-init\n"))
		default:
			w.Write(payload)
		}
	}))
	defer server.Close()

	installer := testInstaller(t)
	installer.HTTPClient = server.Client()
	step := dependency.Step{Method: dependency.MethodInstaller, URL: server.URL + "/rustup-init", ChecksumURL: "{url}.sha256"}

	serveChecksum = sha256Of(payload)
	download, err := installer.resolveDownload(context.Background(), step)
	if err != nil {
		t.Fatalf("resolveDownload: %v", err)
	}
	if _, err := installer.fetch(context.Background(), download, t.TempDir()); err != nil {
		t.Errorf("a matching checksum must be accepted: %v", err)
	}

	serveChecksum = sha256Of([]byte("something else"))
	download, _ = installer.resolveDownload(context.Background(), step)
	if _, err := installer.fetch(context.Background(), download, t.TempDir()); err == nil {
		t.Error("a mismatching checksum must be refused")
	}

	serveChecksum = ""
	if _, err := installer.resolveDownload(context.Background(), step); err == nil {
		t.Error("a checksum that cannot be fetched must stop the install")
	}
}

func TestResolveGradle(t *testing.T) {
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Write([]byte(`{"version":"9.9.3","downloadUrl":"https://services.gradle.org/distributions/gradle-9.9.3-bin.zip",
			"checksum":"4f2135b741f272acc88c168a52202a0a63fceee0cd61ee753da79694cd2b1e4b","snapshot":false,"nightly":false,"broken":false}`))
	}))
	defer server.Close()

	installer := testInstaller(t)
	installer.HTTPClient = server.Client()
	installer.Endpoints.GradleCurrent = server.URL

	download, err := installer.resolve(context.Background(), "gradle_current")
	if err != nil {
		t.Fatalf("resolve: %v", err)
	}
	if download.Version != "9.9.3" || !strings.HasSuffix(download.URL, "gradle-9.9.3-bin.zip") || len(download.SHA256) != 64 {
		t.Errorf("download = %+v", download)
	}
}

// --- archive safety -------------------------------------------------------

type tarEntry struct {
	name, content, link string
}

func buildTarGzEntries(t *testing.T, entries []tarEntry) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "archive.tar.gz")
	file, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	gzipWriter := gzip.NewWriter(file)
	tarWriter := tar.NewWriter(gzipWriter)
	for _, entry := range entries {
		header := &tar.Header{Name: entry.name, Mode: 0o644, Typeflag: tar.TypeReg, Size: int64(len(entry.content))}
		if entry.link != "" {
			header = &tar.Header{Name: entry.name, Mode: 0o777, Typeflag: tar.TypeSymlink, Linkname: entry.link}
		}
		if err := tarWriter.WriteHeader(header); err != nil {
			t.Fatal(err)
		}
		if entry.link == "" {
			if _, err := tarWriter.Write([]byte(entry.content)); err != nil {
				t.Fatal(err)
			}
		}
	}
	tarWriter.Close()
	gzipWriter.Close()
	return path
}

// TestTarSymlinkCannotEscape: a symlink pointing outside the extraction
// directory, followed by a file written through it, is the classic way an
// archive overwrites ~/.bashrc. Both halves must be refused.
func TestTarSymlinkCannotEscape(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlinks need a privilege on Windows")
	}
	outside := t.TempDir()
	for _, entries := range [][]tarEntry{
		{{name: "pkg/escape", link: "../../" + filepath.Base(outside)}, {name: "pkg/escape/.bashrc", content: "pwned"}},
		{{name: "pkg/abs", link: outside}, {name: "pkg/abs/.bashrc", content: "pwned"}},
	} {
		archive := buildTarGzEntries(t, entries)
		if _, err := testInstaller(t).extract(context.Background(), archive, t.TempDir()); err == nil {
			t.Errorf("an escaping symlink was accepted: %+v", entries)
		}
	}
	if _, err := os.Stat(filepath.Join(outside, ".bashrc")); err == nil {
		t.Fatal("a file was written outside the extraction directory")
	}
}

func TestTarSymlinkInsideTheTreeIsKept(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlinks need a privilege on Windows")
	}
	archive := buildTarGzEntries(t, []tarEntry{
		{name: "node/lib/npm-cli.js", content: "// npm"},
		{name: "node/bin/npm", link: "../lib/npm-cli.js"},
	})
	root, err := testInstaller(t).extract(context.Background(), archive, t.TempDir())
	if err != nil {
		t.Fatalf("extract: %v", err)
	}
	content, err := os.ReadFile(filepath.Join(root, "bin", "npm"))
	if err != nil || string(content) != "// npm" {
		t.Errorf("the in-tree link does not resolve: %q, %v", content, err)
	}
}

// TestZipSymlinksAreRealLinks: macOS frameworks inside the Flutter zip are
// symlinks; written out as small text files they break the SDK.
func TestZipSymlinksAreRealLinks(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlinks need a privilege on Windows")
	}
	path := filepath.Join(t.TempDir(), "flutter.zip")
	file, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	writer := zip.NewWriter(file)
	target, _ := writer.Create("flutter/Versions/A/Flutter")
	target.Write([]byte("binary"))
	header := &zip.FileHeader{Name: "flutter/Flutter"}
	header.SetMode(os.ModeSymlink | 0o777)
	link, _ := writer.CreateHeader(header)
	link.Write([]byte("Versions/A/Flutter"))
	escape := &zip.FileHeader{Name: "flutter/escape"}
	escape.SetMode(os.ModeSymlink | 0o777)
	writer.Close()
	file.Close()

	root, err := testInstaller(t).extract(context.Background(), path, t.TempDir())
	if err != nil {
		t.Fatalf("extract: %v", err)
	}
	info, err := os.Lstat(filepath.Join(root, "Flutter"))
	if err != nil || info.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("Flutter should be a symlink, got %v (%v)", info, err)
	}

	// The same entry pointing outside the tree is refused.
	path = filepath.Join(t.TempDir(), "evil.zip")
	file, _ = os.Create(path)
	writer = zip.NewWriter(file)
	evil, _ := writer.CreateHeader(escape)
	evil.Write([]byte("../../../../etc"))
	writer.Close()
	file.Close()
	if _, err := testInstaller(t).extract(context.Background(), path, t.TempDir()); err == nil {
		t.Error("an escaping zip symlink was accepted")
	}
}

// writeExecutable creates an empty executable file, creating its directory.
func writeExecutable(t *testing.T, path string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, nil, 0o755); err != nil {
		t.Fatal(err)
	}
}

// nodeAndFriends is a fresh machine's view of the JavaScript toolchain: npm
// only exists once Node.js is installed, and pnpm is installed through npm.
const nodeAndFriends = `[
	{"name":"node","display_name":"Node.js","category":"RUNTIME","profiles":["web"],"required":true,
	 "verify":{"command":"node","args":["--version"]},
	 "path_entries":[{"path":"${HOME}/node/bin"}],
	 "platforms":{"linux":{"install":[{"method":"package_manager","manager":"apt","packages":["nodejs"]}]}}},
	{"name":"npm","display_name":"npm","category":"PACKAGE_MANAGER","profiles":["web"],"required":true,"requires":["node"],
	 "verify":{"command":"npm","args":["--version"]},
	 "platforms":{"linux":{"install":[{"method":"bundled"}]}}},
	{"name":"pnpm","display_name":"pnpm","category":"PACKAGE_MANAGER","profiles":["web"],"requires":["npm"],
	 "verify":{"command":"pnpm","args":["--version"]},
	 "platforms":{"linux":{"install":[{"method":"language_package","via":"npm","packages":["pnpm"]}]}}}
]`

// TestLanguagePackageUsesAToolInstalledEarlierInTheRun is the fresh machine
// case found on a real Ubuntu run: npm does not exist until Node.js is
// installed a few steps earlier, so pnpm, TypeScript, Bun and uv were planned
// as "npm is not available on this machine" and only a second run installed
// them.
func TestLanguagePackageUsesAToolInstalledEarlierInTheRun(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses Unix executable names")
	}
	h := newHarness(t, nodeAndFriends, "apt")
	nodeBin := filepath.Join(h.home, "node", "bin")
	npmBin := filepath.Join(paths.Home(h.home), "npm", "bin")
	h.installer.Registry.Register(&switchingManager{fakeManager: h.managers["apt"], onInstall: func() {
		writeExecutable(t, filepath.Join(nodeBin, "node"))
		writeExecutable(t, filepath.Join(nodeBin, "npm"))
		writeExecutable(t, filepath.Join(npmBin, "pnpm"))
		h.runner.RespondOK(filepath.Join(nodeBin, "node")+" --version", "v22.11.0")
		h.runner.RespondOK(filepath.Join(nodeBin, "npm")+" --version", "10.9.0")
		h.runner.RespondOK(filepath.Join(nodeBin, "npm")+" install --global pnpm", "added 1 package")
		h.runner.RespondOK(filepath.Join(npmBin, "pnpm")+" --version", "9.12.0")
	}})

	plan := h.plan(t)
	for _, item := range plan.Items {
		if item.Spec.Name == "pnpm" && item.Action != dependency.ActionInstall {
			t.Fatalf("pnpm planned as %s (%s); npm is installed earlier in the same run", item.Action, item.Reason)
		}
	}

	outcomes := h.installer.Execute(context.Background(), plan)
	for _, name := range []string{"node", "npm", "pnpm"} {
		outcome, _ := outcomeFor(outcomes, name)
		if outcome.Status != dependency.StatusInstalled {
			t.Errorf("%s: status = %s %v, want INSTALLED", name, outcome.Status, outcome.Errors)
		}
	}
}

// TestLanguagePackageWithoutItsToolIsStillSkipped: planning ahead only counts
// tools something in the plan will actually provide.
func TestLanguagePackageWithoutItsToolIsStillSkipped(t *testing.T) {
	h := newHarness(t, `[{"name":"pnpm","display_name":"pnpm","category":"PACKAGE_MANAGER","profiles":["web"],
		"verify":{"command":"pnpm","args":["--version"]},
		"platforms":{"linux":{"install":[{"method":"language_package","via":"npm","packages":["pnpm"]}]}}}]`)

	plan := h.plan(t)
	if len(plan.Items) != 1 || plan.Items[0].Action != dependency.ActionSkip ||
		!strings.Contains(plan.Items[0].Reason, "npm is not available") {
		t.Fatalf("plan = %+v, want pnpm skipped because npm is not available", plan.Items)
	}
}

// TestLanguagePackageReportsAFailedPrerequisite: when Node.js cannot be
// installed, pnpm says so instead of failing with an unexplained error.
func TestLanguagePackageReportsAFailedPrerequisite(t *testing.T) {
	h := newHarness(t, nodeAndFriends, "apt")
	h.managers["apt"].fail = true

	outcome, _ := outcomeFor(h.run(t), "pnpm")
	if outcome.Status == dependency.StatusInstalled || !strings.Contains(strings.Join(append(outcome.Errors, outcome.Reason), " "), "npm") {
		t.Errorf("pnpm outcome = %s %q %v, want it blocked by npm", outcome.Status, outcome.Reason, outcome.Errors)
	}
}

// TestBentoToolsWinOverOlderOnesOnPath: with an old distribution npm on PATH
// and the Node.js Bento unpacked in its own directory, packages must be
// installed with Bento's npm, the one the user's shell will run.
func TestBentoToolsWinOverOlderOnesOnPath(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses Unix executable names")
	}
	h := newHarness(t, simpleTool, "apt")
	dir := filepath.Join(h.home, "node", "bin")
	writeExecutable(t, filepath.Join(dir, "npm"))
	h.installer.Environment.AddPath(dir)
	h.runner.AddPath("npm", "/usr/bin/npm")

	if got, err := h.installer.toolPath("npm"); err != nil || got != filepath.Join(dir, "npm") {
		t.Errorf("toolPath(npm) = %q, %v; want Bento's %s", got, err, filepath.Join(dir, "npm"))
	}

	h.installer.OS = "windows"
	if got, _ := h.installer.toolPath("npm"); got != "/usr/bin/npm" {
		t.Errorf("on Windows the inherited PATH comes first, got %q", got)
	}
}

// TestStableLinkIsSavedUnderItsRealName is the VS Code case from a real
// Ubuntu run: Microsoft's link ends in .../linux-deb-x64/stable, the file was
// saved as "stable", and apt refused it ("Unsupported file ... given on
// commandline") because apt only installs a file whose name ends in .deb.
func TestStableLinkIsSavedUnderItsRealName(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/latest/linux-deb-x64/stable", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/stable/abc123/code_1.99.0-1744000000_amd64.deb", http.StatusFound)
	})
	mux.HandleFunc("/stable/abc123/code_1.99.0-1744000000_amd64.deb", func(w http.ResponseWriter, _ *http.Request) {
		w.Write([]byte("a debian package"))
	})
	mux.HandleFunc("/release/asset", func(w http.ResponseWriter, r *http.Request) {
		// GitHub release downloads end at an opaque storage URL and name the
		// file in Content-Disposition instead.
		http.Redirect(w, r, "/storage/8d1f3c2b", http.StatusFound)
	})
	mux.HandleFunc("/storage/8d1f3c2b", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Disposition", `attachment; filename="../../tool-linux-amd64.tar.zst"`)
		w.Write([]byte("an archive"))
	})
	server := httptest.NewTLSServer(mux)
	defer server.Close()

	installer := testInstaller(t)
	installer.HTTPClient = server.Client()
	dir := t.TempDir()

	for url, want := range map[string]string{
		server.URL + "/latest/linux-deb-x64/stable": "code_1.99.0-1744000000_amd64.deb",
		server.URL + "/release/asset":               "tool-linux-amd64.tar.zst",
		// A link that already names the file keeps that name.
		server.URL + "/stable/abc123/code_1.99.0-1744000000_amd64.deb": "code_1.99.0-1744000000_amd64.deb",
	} {
		path, err := installer.fetch(context.Background(), Download{URL: url}, dir)
		if err != nil {
			t.Fatalf("fetch %s: %v", url, err)
		}
		if filepath.Dir(path) != dir || filepath.Base(path) != want {
			t.Errorf("fetch %s saved %s, want %s in %s", url, path, want, dir)
		}
	}
}

// TestLocalPackageAlwaysHasItsExtension: whatever the server called it, the
// file handed to apt ends in .deb and the one handed to dnf in .rpm.
func TestLocalPackageAlwaysHasItsExtension(t *testing.T) {
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Write([]byte("a package"))
	}))
	defer server.Close()

	for manager, extension := range map[string]string{"apt": ".deb", "dnf": ".rpm"} {
		h := newHarness(t, simpleTool, manager)
		h.installer.HTTPClient = server.Client()
		step := dependency.Step{Method: dependency.MethodLocalPackage, Manager: manager,
			URLs: map[string]string{"amd64": server.URL + "/latest/stable"}}
		if err := h.installer.installLocalPackage(context.Background(), step); err != nil {
			t.Fatalf("%s: %v", manager, err)
		}
		calls := h.managers[manager].calls
		if len(calls) != 1 || !strings.HasSuffix(calls[0], extension) {
			t.Errorf("%s was given %v, want a file ending in %s", manager, calls, extension)
		}
	}
}

// TestDownloadsNeverFollowARedirectToPlainHTTP: a vendor link that redirected
// to http:// would let anyone on the network substitute the file, and not
// every vendor publishes a checksum that would catch it.
func TestDownloadsNeverFollowARedirectToPlainHTTP(t *testing.T) {
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "http://downloads.example.invalid/tool.deb", http.StatusFound)
	}))
	defer server.Close()

	installer := testInstaller(t)
	installer.HTTPClient = server.Client()
	_, err := installer.fetch(context.Background(), Download{URL: server.URL + "/tool.deb"}, t.TempDir())
	if err == nil || !strings.Contains(err.Error(), "insecure") {
		t.Fatalf("err = %v, want the plain-HTTP redirect refused", err)
	}
}

// TestEveryLanguagePackageRequiresItsTool: a dependency installed through npm,
// pip or cargo must require, directly or through its own requirements, the
// dependency that provides that tool. That is what installs the tool first,
// lets the plan count on it, and gives a clear reason when it failed.
func TestEveryLanguagePackageRequiresItsTool(t *testing.T) {
	loaded, err := catalog.Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	for _, spec := range loaded.All() {
		for osName, platform := range spec.Platforms {
			for _, step := range platform.Install {
				if step.Method != dependency.MethodLanguagePackage {
					continue
				}
				tools, known := languageTools[step.Via]
				if !known {
					t.Errorf("%s on %s installs through %q, which Bento cannot drive", spec.Name, osName, step.Via)
					continue
				}
				if !requirementsProvide(loaded, spec, osName, tools) {
					t.Errorf("%s on %s installs through %s but requires nothing that provides it", spec.Name, osName, step.Via)
				}
			}
		}
	}
}

func requirementsProvide(loaded *catalog.Catalog, spec dependency.Spec, osName string, tools []string) bool {
	seen := map[string]bool{}
	queue := append([]string{}, spec.Requires...)
	for len(queue) > 0 {
		name := queue[0]
		queue = queue[1:]
		if seen[name] {
			continue
		}
		seen[name] = true
		required, ok := loaded.Lookup(name)
		if !ok {
			continue
		}
		verification := required.VerificationFor(osName)
		provided := []string{verification.Command}
		for _, component := range verification.Components {
			provided = append(provided, component.Command)
		}
		for _, program := range provided {
			for _, tool := range tools {
				if program == tool {
					return true
				}
			}
		}
		queue = append(queue, required.Requires...)
	}
	return false
}

// TestSHA512ChecksumFilesAreEnforced: Microsoft publishes SHA-512, not
// SHA-256, next to the .NET SDK archive, under the versioned file name while
// the stable link has none. A matching archive is accepted and anything else
// refused.
func TestSHA512ChecksumFilesAreEnforced(t *testing.T) {
	payload := []byte("the .NET SDK")
	sum := sha512.Sum512(payload)
	good := hex.EncodeToString(sum[:])
	var published string
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, ".sha512") {
			w.Write([]byte(published + "  dotnet-sdk-10.0.404-linux-x64.tar.gz\n"))
			return
		}
		w.Write(payload)
	}))
	defer server.Close()

	step := dependency.Step{Method: dependency.MethodArchive, ChecksumURL: "{url}.sha512",
		URLs: map[string]string{"amd64": server.URL + "/dotnet-sdk-linux-x64.tar.gz"}}

	for _, tc := range []struct {
		published string
		accept    bool
	}{{good, true}, {strings.Repeat("ab", 64), false}} {
		published = tc.published
		installer := testInstaller(t)
		installer.HTTPClient = server.Client()
		download, err := installer.resolveDownload(context.Background(), step)
		if err != nil {
			t.Fatalf("resolveDownload: %v", err)
		}
		if download.SHA512 != tc.published {
			t.Fatalf("SHA512 = %q, want the published %q", download.SHA512, tc.published)
		}
		_, err = installer.fetch(context.Background(), download, t.TempDir())
		if tc.accept && err != nil {
			t.Errorf("a download matching its SHA-512 was refused: %v", err)
		}
		if !tc.accept && (err == nil || !strings.Contains(err.Error(), "checksum mismatch")) {
			t.Errorf("a download not matching its SHA-512 was accepted (err = %v)", err)
		}
	}
}

// TestNoPackageManagerNamesEveryOneTried: on a machine with none of the
// package managers a tool is packaged for (Alpine has apk), the plan said
// "zypper is not available on this machine", naming only the last one.
func TestNoPackageManagerNamesEveryOneTried(t *testing.T) {
	installer := New(Options{Registry: pkgmanager.NewEmptyRegistry()})
	_, reason := installer.selectStep(dependency.Platform{Install: []dependency.Step{
		{Method: dependency.MethodPackageManager, Manager: "apt", Packages: []string{"git"}},
		{Method: dependency.MethodPackageManager, Manager: "dnf", Packages: []string{"git"}},
		{Method: dependency.MethodPackageManager, Manager: "zypper", Packages: []string{"git"}},
	}})
	if want := "needs apt, dnf or zypper, and this machine has none of them"; reason != want {
		t.Errorf("reason = %q, want %q", reason, want)
	}
}
