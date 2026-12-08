//go:build e2e

// End-to-end tests run the real installer against real vendor downloads,
// real archives and the real shell, with everything confined to a temporary
// home directory: nothing is installed system-wide and no package manager is
// touched. They download a few hundred megabytes, so they only run when asked:
//
//	go test -tags e2e -v -run TestE2E ./internal/installer/
package installer

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/Aryan27-max/bento-box/internal/catalog"
	"github.com/Aryan27-max/bento-box/internal/command"
	"github.com/Aryan27-max/bento-box/internal/dependency"
	"github.com/Aryan27-max/bento-box/internal/detector"
	"github.com/Aryan27-max/bento-box/internal/environment"
	"github.com/Aryan27-max/bento-box/internal/logging"
	"github.com/Aryan27-max/bento-box/internal/pkgmanager"
	"github.com/Aryan27-max/bento-box/internal/resolver"
	"github.com/Aryan27-max/bento-box/internal/services"
	"github.com/Aryan27-max/bento-box/internal/verifier"
)

// e2eCatalog installs three toolchains from their vendors' official archives,
// resolved from live release metadata and checked against published
// checksums, then pnpm through the npm that came with Node.js minutes
// earlier: on a fresh machine npm does not exist when the plan is made.
// Gradle needs a JDK, so it is only included when one is present.
func e2eCatalog(withGradle bool) string {
	deps := `[
	{"name":"go","display_name":"Go","category":"LANGUAGE","profiles":["web"],"required":true,
	 "verify":{"command":"go","args":["version"]},
	 "environment":[{"name":"GOPATH","value":"","from_command":["go","env","GOPATH"]}],
	 "platforms":{"OS":{"install":[{"method":"archive","resolver":"go_stable","install_dir":"go"}]}}},
	{"name":"node","display_name":"Node.js","category":"RUNTIME","profiles":["web"],"required":true,"minimum_version":"20.0.0",
	 "verify":{"command":"node","args":["--version"]},
	 "platforms":{"OS":{"install":[{"method":"archive","resolver":"node_lts","install_dir":"node"}]}}},
	{"name":"npm","display_name":"npm","category":"PACKAGE_MANAGER","profiles":["web"],"required":true,"requires":["node"],
	 "verify":{"command":"npm","args":["--version"]},
	 "platforms":{"OS":{"install":[{"method":"bundled"}]}}},
	{"name":"pnpm","display_name":"pnpm","category":"PACKAGE_MANAGER","profiles":["web"],"requires":["npm"],
	 "verify":{"command":"pnpm","args":["--version"]},
	 "platforms":{"OS":{"install":[{"method":"language_package","via":"npm","packages":["pnpm"]}]}}}`
	if withGradle {
		deps += `,
	{"name":"gradle","display_name":"Gradle","category":"DEVELOPMENT_TOOL","profiles":["web"],
	 "verify":{"command":"gradle","args":["--version"],"pattern":"Gradle ([0-9]+\\.[0-9]+(?:\\.[0-9]+)?)"},
	 "platforms":{"OS":{"install":[{"method":"archive","resolver":"gradle_current","install_dir":"gradle"}]}}}`
	}
	return strings.ReplaceAll(deps+"]", `"OS"`, `"`+runtime.GOOS+`"`)
}

// toolsUnderTest are the programs these tests install. A copy the machine
// already has must not satisfy verification: Bento rightly keeps a tool that
// is installed, and GitHub's Ubuntu runners ship Go, Gradle and .NET in
// /usr/bin itself, so leaving out Homebrew and /usr/local is not enough.
var toolsUnderTest = []string{"go", "gofmt", "gradle", "node", "nodejs", "npm", "npx", "corepack", "pnpm", "pnpx", "dotnet"}

// freshMachinePath returns a PATH that looks like a fresh machine's: one
// directory linking to everything in /usr/bin, /bin, /usr/sbin and /sbin
// except the tools under test. Programs passed in keep are linked first, so
// they win over a system program of the same name.
func freshMachinePath(t *testing.T, keep ...string) string {
	t.Helper()
	hidden := map[string]bool{}
	for _, name := range toolsUnderTest {
		hidden[name] = true
	}
	dir := t.TempDir()
	link := func(name, target string) {
		path := filepath.Join(dir, name)
		if _, err := os.Lstat(path); err == nil {
			return // the first one found wins, as on PATH
		}
		if err := os.Symlink(target, path); err != nil {
			t.Fatalf("linking %s: %v", target, err)
		}
	}
	for _, program := range keep {
		link(filepath.Base(program), program)
	}
	for _, system := range []string{"/usr/bin", "/bin", "/usr/sbin", "/sbin"} {
		entries, err := os.ReadDir(system)
		if err != nil {
			continue
		}
		for _, entry := range entries {
			if !hidden[entry.Name()] {
				link(entry.Name(), filepath.Join(system, entry.Name()))
			}
		}
	}
	return dir
}

func TestE2EArchiveInstallsIntoAnIsolatedHome(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Minute)
	defer cancel()

	// Only Bento's own directories may satisfy verification, so a Go or Node
	// already on this machine cannot make the test pass for it. A JDK stays
	// visible because Gradle needs one to run.
	java, javaErr := exec.LookPath("java")
	var keep []string
	if javaErr == nil {
		if real, err := filepath.EvalSymlinks(java); err == nil {
			java = real
		}
		keep = append(keep, java)
	}
	t.Setenv("PATH", freshMachinePath(t, keep...))

	loaded, err := catalog.LoadFS(fstest.MapFS{
		"profiles.json":         {Data: []byte(`[{"id":"core","name":"Core","order":0},{"id":"web","name":"Web","order":1}]`)},
		"dependencies/e2e.json": {Data: []byte(e2eCatalog(javaErr == nil))},
	})
	if err != nil {
		t.Fatalf("catalog: %v", err)
	}

	home := t.TempDir()
	shellFile := filepath.Join(home, ".bashrc")
	// npm's cache would otherwise land in the real home directory.
	t.Setenv("npm_config_cache", filepath.Join(home, ".npm-cache"))
	runner := command.NewSystemRunner()
	system := detector.System{OS: runtime.GOOS, Arch: runtime.GOARCH, Home: home, OSName: "e2e"}

	newEngine := func() *Installer {
		logger := logging.New(filepath.Join(home, ".bento"))
		runner.Observer = logger.Observer()
		check := verifier.New(runner, runtime.GOOS, home)
		return New(Options{
			Runner: runner, Registry: pkgmanager.NewEmptyRegistry(), Verifier: check,
			Environment: environment.New(runtime.GOOS, home, shellFile, "bash", false),
			Services:    services.New(runner, runtime.GOOS, false),
			Logger:      logger, System: system,
		})
	}
	resolve := func() resolver.Resolution {
		resolution, err := resolver.Resolve(resolver.Request{Catalog: loaded, Profile: "web", OS: runtime.GOOS, Arch: runtime.GOARCH})
		if err != nil {
			t.Fatalf("resolve: %v", err)
		}
		return resolution
	}

	// --- first run: everything is installed and verified -------------------
	engine := newEngine()
	plan := engine.BuildPlan(ctx, resolve(), system)
	outcomes := engine.Execute(ctx, plan)
	for _, outcome := range outcomes {
		t.Logf("%-8s %-18s %s %v", outcome.Name, outcome.Status, outcome.Version, outcome.Errors)
		if !outcome.Status.OK() {
			t.Errorf("%s: %s %v", outcome.Name, outcome.Status, outcome.Errors)
		}
		if outcome.Name != "npm" && outcome.Status != dependency.StatusInstalled {
			t.Errorf("%s: status %s, want INSTALLED from the vendor archive", outcome.Name, outcome.Status)
		}
	}

	// The shell block must make the tools usable in a brand-new shell.
	block, err := os.ReadFile(shellFile)
	if err != nil {
		t.Fatalf("no shell configuration was written: %v", err)
	}
	if bash, err := exec.LookPath("bash"); err == nil {
		script := `. "$1"; go version && node --version && npm --version && pnpm --version`
		output, err := exec.Command(bash, "-c", script, "bash", shellFile).CombinedOutput()
		t.Logf("fresh shell:\n%s", output)
		if err != nil {
			t.Errorf("the tools do not work in a fresh shell: %v\n%s\nblock:\n%s", err, output, block)
		}
	}

	// --- second run: nothing is installed again ----------------------------
	engine = newEngine()
	plan = engine.BuildPlan(ctx, resolve(), system)
	if again := plan.ToInstall(); len(again) != 0 {
		for _, item := range again {
			t.Errorf("second run would reinstall %s (%s)", item.Spec.Name, item.Current.Problem)
		}
	}
	before := string(block)
	engine.Execute(ctx, plan)
	after, _ := os.ReadFile(shellFile)
	if string(after) != before {
		t.Errorf("a second run rewrote the shell block:\n--- before\n%s\n--- after\n%s", before, after)
	}
}

// TestE2EZstdArchive unpacks a real zstd-compressed tarball with the system
// tar, the way Ollama's Linux release is installed.
func TestE2EZstdArchive(t *testing.T) {
	if _, err := exec.LookPath("zstd"); err != nil {
		t.Skip("zstd is not installed")
	}
	// Laid out like Ollama's release: bin/ and lib/ at the top level.
	source := t.TempDir()
	for _, dir := range []string{"bin", "lib"} {
		if err := os.MkdirAll(filepath.Join(source, dir), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(source, "bin", "tool"), []byte("#!/bin/sh\necho tool 1.2.3\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	archive := filepath.Join(t.TempDir(), "tool-linux-amd64.tar.zst")
	if output, err := exec.Command("tar", "--zstd", "-cf", archive, "-C", source, "bin", "lib").CombinedOutput(); err != nil {
		t.Skipf("this tar cannot create zstd archives: %v\n%s", err, output)
	}

	installer := testInstaller(t)
	installer.Runner = command.NewSystemRunner()
	root, err := installer.extract(context.Background(), archive, t.TempDir())
	if err != nil {
		t.Fatalf("extract: %v", err)
	}
	output, err := exec.Command(filepath.Join(root, "bin", "tool")).Output()
	if err != nil || strings.TrimSpace(string(output)) != "tool 1.2.3" {
		t.Errorf("the unpacked tool does not run: %q %v", output, err)
	}
}

// TestE2EDotnetFromTheOfficialArchive installs the .NET SDK the way Debian
// and openSUSE get it, using the shipped catalog entry as it is: with no
// package manager available, the official archive is the step that runs, and
// it must pass Microsoft's published SHA-512 and work in a fresh shell. The
// SDK needs ICU, which desktop distributions include.
func TestE2EDotnetFromTheOfficialArchive(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("the archive is the Linux fallback")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Minute)
	defer cancel()
	t.Setenv("PATH", freshMachinePath(t))

	shipped, err := catalog.Load()
	if err != nil {
		t.Fatalf("catalog: %v", err)
	}
	spec, ok := shipped.Lookup("dotnet")
	if !ok {
		t.Fatal("the catalog has no dotnet")
	}
	spec.Profiles, spec.Requires = []string{"web"}, nil
	data, err := json.Marshal([]dependency.Spec{spec})
	if err != nil {
		t.Fatal(err)
	}
	loaded, err := catalog.LoadFS(fstest.MapFS{
		"profiles.json":         {Data: []byte(`[{"id":"core","name":"Core","order":0},{"id":"web","name":"Web","order":1}]`)},
		"dependencies/e2e.json": {Data: data},
	})
	if err != nil {
		t.Fatalf("catalog: %v", err)
	}

	home := t.TempDir()
	shellFile := filepath.Join(home, ".bashrc")
	t.Setenv("DOTNET_CLI_HOME", home)
	runner := command.NewSystemRunner()
	system := detector.System{OS: runtime.GOOS, Arch: runtime.GOARCH, Home: home, OSName: "e2e"}
	engine := New(Options{
		Runner: runner, Registry: pkgmanager.NewEmptyRegistry(), Verifier: verifier.New(runner, runtime.GOOS, home),
		Environment: environment.New(runtime.GOOS, home, shellFile, "bash", false),
		Services:    services.New(runner, runtime.GOOS, false),
		Logger:      logging.New(filepath.Join(home, ".bento")), System: system,
	})
	resolution, err := resolver.Resolve(resolver.Request{Catalog: loaded, Profile: "web", OS: runtime.GOOS, Arch: runtime.GOARCH})
	if err != nil {
		t.Fatalf("resolve: %v", err)
	}

	outcomes := engine.Execute(ctx, engine.BuildPlan(ctx, resolution, system))
	if len(outcomes) != 1 || outcomes[0].Status != dependency.StatusInstalled {
		t.Fatalf("outcomes = %+v, want .NET INSTALLED from the archive", outcomes)
	}
	t.Logf("%s %s via %s", outcomes[0].Name, outcomes[0].Version, outcomes[0].Source)

	output, err := exec.Command("bash", "-c", `. "$1"; dotnet --version`, "bash", shellFile).CombinedOutput()
	if err != nil || strings.TrimSpace(string(output)) != outcomes[0].Version {
		t.Errorf("dotnet in a fresh shell: %q %v, want %s", output, err, outcomes[0].Version)
	}
}
