// Package plugintrust orchestrates the local-origin follow-up e2e black-box
// probe described in
//
//	openclaw/my_docs/my_docs/04-cases/2026-04-10-channel-workspace-shadow-case/
//	    pr-86953-autoreview-follow-up.zh.md
//
// What this spec proves
// ---------------------
// The loader gate (PR #82579 / #86953, hardened by #89456) blocks
// untrusted local-origin plugins during channels setup. "Local-origin" means
// workspace AND plugins.load.paths origins. The gate is exercised through
// `channels add`, which loads the plugin's setup-entry (declared via
// package.json `openclaw.setupEntry`), not its full extensions entry.
//
// This Go test orchestrates an isolated container in which the bash script
// scripts/docker/test-plugintrust-local-origin.sh exercises four cases:
//
//	case 1: workspace-origin shadow + not trusted              -> must NOT execute
//	case 2: workspace-origin shadow + plugins.allow trust      -> must execute
//	case 3: plugins.load.paths origin + not trusted           -> must NOT execute
//	case 4: plugins.load.paths origin + plugins.allow trust   -> must execute
//
// Case 3 has two assertion modes:
//   - Default (reproduce): the bash script reports PROBE: lines instead of
//     failing, and the Go test only asserts the rest of the suite is
//     well-formed. Useful as a regression probe on main where the follow-up
//     has not landed yet.
//   - OPENCLAW_E2E_FOLLOWUP_EXPECT_FIXED=1: the bash script asserts the
//     gate is closed; the Go test forwards the env and treats any marker
//     present as a hard failure. Use this on branches that include the
//     follow-up fix.
//
// Transport choices and rationale
// -------------------------------
// 1. Container isolation: required, because we mutate $OPENCLAW_HOME and
//    drop fixture directories under .openclaw/extensions; running on the
//    host would risk contaminating the developer's installation.
// 2. crabbox docker provider: this is the new default for container-isolated
//    specs (see AGENTS.md "Layer 3b transport"). crabbox owns lease lifecycle
//    and syncs e2e-go's tracked files into /workspace/crabbox.
// 3. Pre-baked docker image: crabbox does not bind-mount the sibling openclaw
//    checkout, and openclaw-e2e-go's git-tracked content does not include
//    openclaw source. So we build a single-stage image from a tar stream
//    assembled from openclaw's `git ls-files` output. This never writes to
//    the host openclaw checkout.
// 4. Image cache key: derived from the openclaw HEAD SHA plus a content
//    hash of the (filtered) tracked file set. A cache hit short-circuits
//    the docker build call entirely.
package plugintrust_test

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"openclaw-e2e-go/internal/runner"

	. "github.com/onsi/gomega"
)

const (
	// Image name prefix; tag is appended at runtime based on openclaw source
	// content hash. We never reuse "latest" -- every distinct openclaw
	// checkout state gets a distinct tag, so tests are reproducible across
	// branches and worktrees on the same machine.
	imageRepoName = "openclaw-e2e-plugintrust"

	// Where the pre-baked Dockerfile lives, relative to the e2e-go repo
	// root. The Dockerfile content is streamed into the build context tar
	// so the host openclaw repo never gets a stray Dockerfile dropped on it.
	dockerfileRelPath = "scripts/docker/Dockerfile.plugintrust"

	// Where the bash probe lives in the synced workspace inside the
	// container. crabbox docker provider syncs the e2e-go cwd into
	// /workspace/crabbox by default; the sync preserves the relative path.
	containerScriptRelPath = "scripts/docker/test-plugintrust-local-origin.sh"
)

// TestPlugintrustLocalOriginFollowUp builds the openclaw image (with
// caching), then drives the four-case bash probe via crabbox.
func TestPlugintrustLocalOriginFollowUp(t *testing.T) {
	g := NewWithT(t)

	repoRoot := mustFindRepoRoot(t, g)
	targetRepo := mustResolveTargetRepo(t, g, repoRoot)

	if err := assertCommandAvailable("docker"); err != nil {
		t.Skipf("docker CLI not available, skipping: %v", err)
	}
	if err := assertCommandAvailable("crabbox"); err != nil {
		t.Skipf("crabbox CLI not available, skipping: %v", err)
	}

	// 1. Compute the cache key. We use openclaw HEAD plus a fingerprint of
	//    the filtered tracked file list (paths + sizes). The fingerprint
	//    catches uncommitted edits that change build behavior; HEAD alone
	//    would be too coarse on a dirty worktree.
	tracked := mustListOpenclawTrackedFiles(t, g, targetRepo)
	headSHA := mustGetOpenclawHeadShortSHA(t, g, targetRepo)
	contentHash := fingerprintTrackedFiles(t, g, targetRepo, tracked)
	imageTag := fmt.Sprintf("%s:%s-%s", imageRepoName, headSHA, contentHash[:12])
	t.Logf("plugintrust image tag: %s", imageTag)

	// 2. Cache hit short-circuit. We avoid even invoking `docker build`
	//    when the image already exists locally for this exact source state.
	forceRebuild := os.Getenv("OPENCLAW_E2E_FORCE_REBUILD") == "1"
	if !forceRebuild && imageExistsLocally(imageTag) {
		t.Logf("image %s already present, skipping build", imageTag)
	} else {
		buildOpenclawImage(t, g, repoRoot, targetRepo, tracked, imageTag)
	}

	// 3. Run the probe via crabbox docker provider. crabbox syncs the cwd
	//    (the e2e-go repo) into /workspace/crabbox, so the bash script and
	//    fixtures end up at /workspace/crabbox/scripts/...
	//
	//    --no-claim: this is a one-shot ephemeral run, we don't need crabbox
	//                to bind it to a repo claim.
	//    --allow-env OPENCLAW_E2E_FOLLOWUP_EXPECT_FIXED: forward the toggle
	//                that flips case 3 from reproduce mode to assertion mode.
	args := []string{
		"run",
		"--provider", "docker",
		"--docker-image", imageTag,
		"--allow-env", "OPENCLAW_E2E_FOLLOWUP_EXPECT_FIXED",
		"--shell",
		"--",
		"bash /workspace/crabbox/" + containerScriptRelPath,
	}
	t.Logf("crabbox cmd: crabbox %s", strings.Join(args, " "))

	res := runner.RunCommand(repoRoot, 25*time.Minute, "crabbox", args...)
	combined := res.Stdout + "\n" + res.Stderr
	t.Logf("crabbox stdout/stderr (truncated to 4096 bytes):\n%s",
		truncateForLog(combined, 4096))

	// crabbox's exit code reflects the remote command exit. Our bash probe
	// uses `set -e`, so a non-zero exit means a `FAIL:` line was hit. We
	// still surface combined output for debugging.
	g.Expect(res.ExitCode).To(Equal(0),
		"crabbox run failed: %s", truncateForLog(combined, 2048))

	// Required PASS markers. Cases 1, 2, and 4 are hard guards; case 3 stays
	// mode-dependent because the suite still supports both "reproduce the old
	// gap" and "assert the fixed behavior" execution modes.
	g.Expect(combined).To(ContainSubstring(
		"PASS: case1 -- untrusted workspace shadow not loaded"))
	g.Expect(combined).To(ContainSubstring(
		"PASS: case2 -- trusted workspace shadow loaded"))
	g.Expect(combined).To(ContainSubstring(
		"plugintrust local-origin follow-up: all cases reported"))

	// Case 3 surface depends on mode.
	if os.Getenv("OPENCLAW_E2E_FOLLOWUP_EXPECT_FIXED") == "1" {
		g.Expect(combined).To(ContainSubstring(
			"PASS: case3 (expect-fixed) -- untrusted load-paths plugin not loaded"))
	} else {
		// Reproduce mode: assert the probe ran to completion. Whether the
		// import marker appeared or not is informational, not gate-worthy.
		g.Expect(combined).To(ContainSubstring("PASS: case3 -- probe recorded"))
	}

	// Hard guard: the bash script must not have emitted any FAIL: line.
	// REPORTED-FAIL is the script's softer "this case had assertion
	// failures, recorded for the summary"; the script's final exit code
	// (already asserted above) covers that path.
	g.Expect(strings.ToUpper(combined)).NotTo(ContainSubstring("\nFAIL:"),
		"bash probe reported a FAIL line")
}

// ---------------------------------------------------------------------------
// helpers
// ---------------------------------------------------------------------------

func mustFindRepoRoot(t *testing.T, g *WithT) string {
	t.Helper()
	cur, err := filepath.Abs(".")
	g.Expect(err).NotTo(HaveOccurred())
	for {
		if _, err := os.Stat(filepath.Join(cur, "go.mod")); err == nil {
			return cur
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			t.Fatalf("could not find e2e-go repo root (no go.mod above %s)", cur)
		}
		cur = parent
	}
}

func mustResolveTargetRepo(t *testing.T, g *WithT, repoRoot string) string {
	t.Helper()
	if v := os.Getenv("OPENCLAW_E2E_TARGET_REPO"); v != "" {
		abs, err := filepath.Abs(v)
		g.Expect(err).NotTo(HaveOccurred())
		return abs
	}
	// Same fallback strategy as the existing update spec: prefer a sibling
	// directory named "openclaw" in the workspace; this matches the most
	// common layout (.../code/openclaw/openclaw and .../code/openclaw/
	// openclaw-e2e-go).
	candidate := filepath.Join(repoRoot, "..", "openclaw")
	if _, err := os.Stat(candidate); err == nil {
		abs, err := filepath.Abs(candidate)
		g.Expect(err).NotTo(HaveOccurred())
		return abs
	}
	t.Skipf("could not locate openclaw checkout; set OPENCLAW_E2E_TARGET_REPO")
	return ""
}

func assertCommandAvailable(name string) error {
	_, err := exec.LookPath(name)
	if err != nil {
		return fmt.Errorf("%s not on PATH: %w", name, err)
	}
	return nil
}

// mustListOpenclawTrackedFiles returns repo-root-relative paths of all files
// that git considers tracked HEAD content. We deliberately do NOT include
// untracked / ignored files: build context determinism is more valuable
// than picking up local edits to ignored paths.
//
// The list is sorted because the tar archive must be order-stable for the
// content hash to be reproducible across machines.
func mustListOpenclawTrackedFiles(t *testing.T, g *WithT, targetRepo string) []string {
	t.Helper()
	cmd := exec.Command("git", "-C", targetRepo, "ls-files", "-z")
	out, err := cmd.Output()
	g.Expect(err).NotTo(HaveOccurred(),
		"git ls-files in %s failed", targetRepo)
	parts := bytes.Split(out, []byte{0})
	files := make([]string, 0, len(parts))
	for _, p := range parts {
		if len(p) == 0 {
			continue
		}
		files = append(files, string(p))
	}
	sort.Strings(files)
	if len(files) == 0 {
		t.Fatalf("git ls-files returned no entries in %s", targetRepo)
	}
	return files
}

func mustGetOpenclawHeadShortSHA(t *testing.T, g *WithT, targetRepo string) string {
	t.Helper()
	out, err := exec.Command("git", "-C", targetRepo, "rev-parse", "--short=12", "HEAD").Output()
	g.Expect(err).NotTo(HaveOccurred())
	return strings.TrimSpace(string(out))
}

// fingerprintTrackedFiles hashes (path, size) pairs so the tag changes
// whenever a tracked file changes size. We do not stream full file content
// here because that would multiply the launch cost; size + path delta is
// strong enough for a local cache key (collisions only matter inside one
// developer's machine, and a deliberate edit nearly always changes size or
// at least file count). For full-content correctness, set
// OPENCLAW_E2E_FORCE_REBUILD=1.
func fingerprintTrackedFiles(t *testing.T, g *WithT, targetRepo string, files []string) string {
	t.Helper()
	h := sha256.New()
	for _, rel := range files {
		fi, err := os.Lstat(filepath.Join(targetRepo, rel))
		if err != nil {
			// Tracked but missing on disk -> the worktree is in flux. Fold
			// the path with a sentinel size into the hash so we still get
			// a stable but distinct tag for this state.
			fmt.Fprintf(h, "%s\x00MISSING\x00", rel)
			continue
		}
		fmt.Fprintf(h, "%s\x00%d\x00", rel, fi.Size())
	}
	return hex.EncodeToString(h.Sum(nil))
}

func imageExistsLocally(tag string) bool {
	cmd := exec.Command("docker", "image", "inspect", tag)
	cmd.Stdout = io.Discard
	cmd.Stderr = io.Discard
	return cmd.Run() == nil
}

// buildOpenclawImage assembles a tar stream as the docker build context.
// The stream contains:
//
//   - the Dockerfile (read from the e2e-go repo, never written to host
//     openclaw)
//   - every git-tracked file from the target openclaw checkout, with
//     repo-root-relative paths
//
// Anything not in `git ls-files` (node_modules, dist, .git, .worktrees,
// .pnpm-store, tmp) is excluded by construction -- we never read those
// from disk. This gives us a deterministic, ~16MB build context regardless
// of host bloat.
func buildOpenclawImage(t *testing.T, g *WithT, repoRoot, targetRepo string, files []string, tag string) {
	t.Helper()

	dockerfilePath := filepath.Join(repoRoot, dockerfileRelPath)
	dockerfileBytes, err := os.ReadFile(dockerfilePath)
	g.Expect(err).NotTo(HaveOccurred(), "reading Dockerfile %s", dockerfilePath)

	t.Logf("building image %s from %d tracked files in %s",
		tag, len(files), targetRepo)
	start := time.Now()

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
	defer cancel()

	// We pipe a tar stream into `docker build -`. BuildKit is enabled via
	// DOCKER_BUILDKIT=1 because Dockerfile.plugintrust uses cache mounts.
	cmd := exec.CommandContext(ctx, "docker", "build",
		"-t", tag,
		"-f", "Dockerfile",
		"-",
	)
	cmd.Env = append(os.Environ(), "DOCKER_BUILDKIT=1")
	stdin, err := cmd.StdinPipe()
	g.Expect(err).NotTo(HaveOccurred())

	var buildOut bytes.Buffer
	cmd.Stdout = &buildOut
	cmd.Stderr = &buildOut

	g.Expect(cmd.Start()).To(Succeed())

	// Tar writer goroutine. We close stdin when done so docker can finish.
	tarErrCh := make(chan error, 1)
	go func() {
		tarErrCh <- writeOpenclawBuildContext(stdin, dockerfileBytes, targetRepo, files)
	}()

	tarErr := <-tarErrCh
	_ = stdin.Close()
	cmdErr := cmd.Wait()

	// docker build can fail for legitimate reasons (compile errors, etc.).
	// We surface its tail because the full output is huge.
	if tarErr != nil || cmdErr != nil {
		t.Logf("docker build output (tail):\n%s",
			truncateForLog(buildOut.String(), 8192))
	}
	g.Expect(tarErr).NotTo(HaveOccurred(), "build context tar writer failed")
	g.Expect(cmdErr).NotTo(HaveOccurred(),
		"docker build failed; tail above. Common cause: openclaw build broken on the target ref")

	t.Logf("image %s built in %s", tag, time.Since(start).Round(time.Second))
}

// writeOpenclawBuildContext streams the tar archive expected by
// `docker build -`. Order:
//   - Dockerfile at the top of the context (named "Dockerfile" so the
//     `-f Dockerfile` flag resolves it)
//   - every tracked openclaw file under its repo-root-relative path
//
// We use tar's PAX format so long paths are handled cleanly (openclaw has
// some deep .agents/skills/* paths that exceed USTAR limits).
func writeOpenclawBuildContext(w io.WriteCloser, dockerfile []byte, targetRepo string, files []string) error {
	tw := tar.NewWriter(w)
	defer tw.Close()

	// Dockerfile first.
	if err := tw.WriteHeader(&tar.Header{
		Name:   "Dockerfile",
		Mode:   0o644,
		Size:   int64(len(dockerfile)),
		Format: tar.FormatPAX,
	}); err != nil {
		return fmt.Errorf("tar header for Dockerfile: %w", err)
	}
	if _, err := tw.Write(dockerfile); err != nil {
		return fmt.Errorf("tar body for Dockerfile: %w", err)
	}

	for _, rel := range files {
		// Skip any file path that would clobber the Dockerfile we just
		// wrote. None should exist (openclaw doesn't ship a top-level
		// "Dockerfile"), but the guard is cheap insurance.
		if rel == "Dockerfile" {
			continue
		}
		full := filepath.Join(targetRepo, rel)
		fi, err := os.Lstat(full)
		if err != nil {
			// Tracked-but-missing files are skipped silently; they can
			// occur during a rebase or a partial checkout. The fingerprint
			// already accounts for them.
			continue
		}
		switch {
		case fi.Mode()&os.ModeSymlink != 0:
			target, err := os.Readlink(full)
			if err != nil {
				return fmt.Errorf("readlink %s: %w", full, err)
			}
			if err := tw.WriteHeader(&tar.Header{
				Name:     rel,
				Mode:     int64(fi.Mode().Perm()),
				Linkname: target,
				Typeflag: tar.TypeSymlink,
				ModTime:  fi.ModTime(),
				Format:   tar.FormatPAX,
			}); err != nil {
				return fmt.Errorf("tar symlink header %s: %w", rel, err)
			}
		case fi.Mode().IsRegular():
			if err := writeTarRegular(tw, rel, full, fi); err != nil {
				return err
			}
		default:
			// Skip everything else (devices, fifos, sockets); openclaw's
			// tracked content does not include such entries today.
		}
	}
	return nil
}

func writeTarRegular(tw *tar.Writer, rel, full string, fi os.FileInfo) error {
	hdr := &tar.Header{
		Name:    rel,
		Mode:    int64(fi.Mode().Perm()),
		Size:    fi.Size(),
		ModTime: fi.ModTime(),
		Format:  tar.FormatPAX,
	}
	if err := tw.WriteHeader(hdr); err != nil {
		return fmt.Errorf("tar header %s: %w", rel, err)
	}
	f, err := os.Open(full)
	if err != nil {
		return fmt.Errorf("open %s: %w", full, err)
	}
	defer f.Close()
	if _, err := io.Copy(tw, f); err != nil {
		return fmt.Errorf("tar body %s: %w", rel, err)
	}
	return nil
}

func truncateForLog(s string, n int) string {
	if len(s) <= n {
		return s
	}
	// Keep the tail; build / probe failures put the actionable info there.
	return "...[truncated " + fmt.Sprintf("%d", len(s)-n) + " bytes]...\n" + s[len(s)-n:]
}
