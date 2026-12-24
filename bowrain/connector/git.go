package connector

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net/netip"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	venueconn "github.com/neokapi/neokapi/core/venue/connector"

	platconn "github.com/neokapi/neokapi/bowrain/core/connector"
	"github.com/neokapi/neokapi/bowrain/forge"
	"github.com/neokapi/neokapi/bowrain/safehttp"
	"github.com/neokapi/neokapi/core/registry"
)

// gitAllowProtocol is the value forced into GIT_ALLOW_PROTOCOL for every git
// invocation. It backs validateRepoURL inside git itself: even if a crafted
// URL slipped through, git would refuse any transport but https, including
// ext::, fd::, ssh, git:// and local file paths.
const gitAllowProtocol = "https"

// refNameRe is a conservative allowlist for git branch / ref names. It permits
// alphanumerics plus a handful of separators commonly seen in branch names
// (slash, dot, dash, underscore). It deliberately excludes whitespace, control
// characters, and shell/option metacharacters.
var refNameRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._/-]*$`)

// validateRepoURL rejects repository URLs the server will not contact. A
// repository URL is tenant input, and the server clones, pulls and pushes it
// from inside its own network. Only https is accepted. It is the one
// transport whose destination the connector can pin to a vetted address
// (see remoteArgs). ssh, git://, the scp-like "user@host:path" form, local
// paths, transport helpers (ext::, fd::) and any value beginning with '-' are
// rejected. The address itself is vetted when a command runs, because DNS
// answers then may differ from DNS answers now.
func validateRepoURL(repoURL string) error {
	if repoURL == "" {
		return errors.New("git connector requires a non-empty 'repo' URL")
	}
	if strings.HasPrefix(repoURL, "-") {
		return errors.New("git repo URL may not begin with '-'")
	}
	for _, r := range repoURL {
		if r < 0x20 || r == 0x7f {
			return errors.New("git repo URL contains a control character")
		}
	}
	u, err := url.Parse(repoURL)
	if err != nil || !strings.EqualFold(u.Scheme, "https") || u.Hostname() == "" {
		return errors.New("git repo URL is not an https URL; the git connector reaches repositories over https only")
	}
	return nil
}

// validateBranch rejects branch / ref names that could be parsed as options or
// that contain control characters or whitespace.
func validateBranch(branch string) error {
	if branch == "" {
		return errors.New("git branch may not be empty")
	}
	if strings.HasPrefix(branch, "-") {
		return fmt.Errorf("git branch %q may not begin with '-'", branch)
	}
	if !refNameRe.MatchString(branch) {
		return fmt.Errorf("git branch %q contains disallowed characters", branch)
	}
	return nil
}

// validate checks the connector's repo URL and branch before any git exec.
func (c *GitConnector) validate() error {
	if err := validateRepoURL(c.repoURL); err != nil {
		return err
	}
	return validateBranch(c.branch)
}

// gitCommand builds an exec.Cmd for git with GIT_ALLOW_PROTOCOL pinned to the
// safe transport set as defense-in-depth. git reads no system or global
// configuration and no GIT_CONFIG_* variable the process inherited, whose
// url.<base>.insteadOf or http.proxy entries could send a command somewhere
// other than the URL vetted. Proxy variables are left out
// of its environment for the same reason: a proxy does the connecting, so the
// address a remote command is pinned to would not be the address dialed.
func gitCommand(ctx context.Context, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, "git", args...)
	env := make([]string, 0, len(os.Environ())+1)
	for _, kv := range os.Environ() {
		name, _, _ := strings.Cut(kv, "=")
		if !isProxyVar(name) && !strings.HasPrefix(name, "GIT_CONFIG") {
			env = append(env, kv)
		}
	}
	env = append(env,
		"GIT_ALLOW_PROTOCOL="+gitAllowProtocol,
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_CONFIG_GLOBAL="+os.DevNull,
	)
	cmd.Env = env
	return cmd
}

// isProxyVar reports whether name is an environment variable curl reads a
// proxy from.
func isProxyVar(name string) bool {
	switch strings.ToLower(name) {
	case "http_proxy", "https_proxy", "all_proxy", "no_proxy":
		return true
	}
	return false
}

// remoteArgs vets the remote a git command will contact and returns the
// global flags that hold the command to the vetted addresses:
//
//   - http.curloptResolve pins host:port to the addresses that passed the
//     policy, so a DNS answer that changes between the vet and the connect
//     cannot move the transfer.
//   - http.followRedirects=false refuses every redirect, so the server
//     cannot hand the transfer to another host.
//   - submodule recursion is off, so no URL from the repository's own
//     content is ever contacted.
//
// The policy is safehttp's: loopback, private, link-local, CGNAT, multicast
// and unspecified addresses are refused, on any port.
func remoteArgs(ctx context.Context, remoteURL string) ([]string, error) {
	if err := validateRepoURL(remoteURL); err != nil {
		return nil, err
	}
	u, err := url.Parse(remoteURL)
	if err != nil {
		return nil, fmt.Errorf("git repo URL: %w", safehttp.WithoutAddress(err))
	}
	host := u.Hostname()
	addrs, err := safehttp.NewPolicy().VetHost(ctx, host)
	if err != nil {
		return nil, err
	}
	args := []string{
		"-c", "http.followRedirects=false",
		"-c", "submodule.recurse=false",
		"-c", "fetch.recurseSubmodules=false",
	}
	if _, err := netip.ParseAddr(host); err == nil {
		return args, nil // an IP literal: there is no name to resolve
	}
	port := u.Port()
	if port == "" {
		port = "443"
	}
	pinned := make([]string, len(addrs))
	for i, a := range addrs {
		if a.Is6() && !a.Is4In6() {
			pinned[i] = "[" + a.String() + "]"
		} else {
			pinned[i] = a.Unmap().String()
		}
	}
	return append(args, "-c", "http.curloptResolve="+host+":"+port+":"+strings.Join(pinned, ",")), nil
}

// addressRe finds an address in what git prints.
var addressRe = regexp.MustCompile(`[A-Za-z][A-Za-z0-9+.-]*://[^\s'"]+`)

// gitOutput is what a git command printed, with every address cut to its path.
// git names the remote in its errors, and a remote can carry a password, a
// token or a query. remote is the address the command was given. It is looked
// for as it is written, because it can hold a space or a quote.
func gitOutput(out []byte, remote string) string {
	text := string(out)
	if u, err := url.Parse(remote); err == nil && u.Host != "" {
		label := safehttp.LogAddress(remote)
		text = strings.ReplaceAll(text, remote, label)
		if userinfo := writtenUserinfo(remote); userinfo != "" {
			// git leaves the user information out of most messages, and only
			// the password out of the others.
			text = strings.ReplaceAll(text, strings.Replace(remote, userinfo+"@", "", 1), label)
			user, _, _ := strings.Cut(userinfo, ":")
			for _, name := range []string{user, u.User.Username()} {
				text = strings.ReplaceAll(text, "://"+name+"@", "://")
			}
		}
	}
	return addressRe.ReplaceAllStringFunc(text, func(address string) string {
		if label := safehttp.LogAddress(address); label != "" {
			return label
		}
		return "[address]"
	})
}

// writtenUserinfo is the user information of address as it is written there,
// before any decoding.
func writtenUserinfo(address string) string {
	_, rest, _ := strings.Cut(address, "://")
	if i := strings.IndexAny(rest, "/?#"); i >= 0 {
		rest = rest[:i]
	}
	return rest[:max(strings.LastIndex(rest, "@"), 0)]
}

// GitConnector fetches and publishes localization content from Git repositories.
// It clones/pulls repos, discovers resource files via glob patterns,
// and uses a FileConnector internally for reading/writing.
type GitConnector struct {
	id             string
	name           string
	repoURL        string
	branch         string
	localPath      string
	patterns       []string // glob patterns to discover resource files
	shallow        bool     // clone with --depth 1 --no-tags
	authEnv        []string // extra env for remote commands (forge token auth)
	formatRegistry *registry.FormatRegistry
	fileConnector  *FileConnector
	config         map[string]string
}

// NewGitConnector creates a new GitConnector.
//
// The optional "shallow": "true" config key (used by one-shot harvesters of
// user-supplied repositories such as the context scan) clones with --depth 1
// --no-tags, bounding the fetch to the tip of the single requested branch.
// Every remote command refuses redirects; see remoteArgs.
func NewGitConnector(formatReg *registry.FormatRegistry, config map[string]string) (*GitConnector, error) {
	repoURL := config["repo"]
	if repoURL == "" {
		return nil, errors.New("git connector requires 'repo' config")
	}
	if err := validateRepoURL(repoURL); err != nil {
		return nil, err
	}
	branch := config["branch"]
	if branch == "" {
		branch = "main"
	}
	if err := validateBranch(branch); err != nil {
		return nil, err
	}
	// The directory and the id are named in messages, so neither takes the
	// query or the user information of the address.
	address := safehttp.LogAddress(repoURL)
	base := filepath.Base(address)
	id := config["id"]
	if id == "" {
		id = "git-" + base
	}
	localPath := config["local_path"]
	if localPath == "" {
		localPath = filepath.Join(os.TempDir(), "neokapi-git-"+base+"-"+checkoutDigest(config[WorkspaceConfigKey], id, address, branch))
	}
	patterns := strings.Split(config["patterns"], ",")
	if len(patterns) == 1 && patterns[0] == "" {
		// Default content globs, shared with the setup wizard's detection
		// (forge.DetectRepoContent). Includes Markdown/MDX so a plain
		// README/docs repository ingests its documents instead of nothing.
		patterns = forge.DefaultContentPatterns()
	}

	return &GitConnector{
		id:             id,
		name:           config["name"],
		repoURL:        repoURL,
		branch:         branch,
		localPath:      localPath,
		patterns:       patterns,
		shallow:        config["shallow"] == "true",
		formatRegistry: formatReg,
		config:         config,
	}, nil
}

func (c *GitConnector) ID() string                   { return c.id }
func (c *GitConnector) Name() string                 { return c.name }
func (c *GitConnector) Category() venueconn.Category { return venueconn.CategoryCode }

func (c *GitConnector) Configure(config map[string]string) error {
	maps.Copy(c.config, config)
	return nil
}

func (c *GitConnector) Close() error { return nil }

// SetAuthEnv sets extra environment variables injected into remote git
// commands (clone/pull/push). The forge connector uses it to carry a
// per-fetch credential as an http.extraHeader, keeping the token out of the
// repo URL and argv.
func (c *GitConnector) SetAuthEnv(env []string) { c.authEnv = env }

// remoteGitCommand builds a git command for an operation that contacts
// remoteURL, held to its vetted addresses, with the connector's auth env (if
// any) appended. It fails when the remote is refused.
func (c *GitConnector) remoteGitCommand(ctx context.Context, remoteURL string, args ...string) (*exec.Cmd, error) {
	cmd, err := vettedGitCommand(ctx, remoteURL, args...)
	if err != nil {
		return nil, err
	}
	cmd.Env = append(cmd.Env, c.authEnv...)
	return cmd, nil
}

// vettedGitCommand builds a git command whose global flags hold it to the
// vetted addresses of remoteURL.
func vettedGitCommand(ctx context.Context, remoteURL string, args ...string) (*exec.Cmd, error) {
	global, err := remoteArgs(ctx, remoteURL)
	if err != nil {
		return nil, err
	}
	return gitCommand(ctx, append(global, args...)...), nil
}

// errForeignCheckout refuses a checkout of another repository.
var errForeignCheckout = errors.New("git: the checkout does not belong to this connector's repository")

// ownOrigin reports whether a pull from origin and a push to it both contact
// the connector's own address and no other, as git resolves them. A checkout
// git cannot answer for is not the connector's.
func (c *GitConnector) ownOrigin(ctx context.Context) (bool, error) {
	for _, direction := range [][]string{nil, {"--push"}} {
		args := append([]string{"-C", c.localPath, "remote", "get-url", "--all"}, direction...)
		out, err := gitCommand(ctx, append(args, "origin")...).Output()
		if _, answered := errors.AsType[*exec.ExitError](err); answered && ctx.Err() == nil {
			return false, nil
		}
		if err != nil {
			return false, fmt.Errorf("git remote get-url origin: %w", err)
		}
		if strings.TrimSuffix(string(out), "\n") != c.repoURL {
			return false, nil
		}
	}
	return true, nil
}

// requireOwnOrigin fails unless origin is the connector's own address.
func (c *GitConnector) requireOwnOrigin(ctx context.Context) error {
	own, err := c.ownOrigin(ctx)
	if err == nil && !own {
		err = errForeignCheckout
	}
	return err
}

// discardCheckout removes a checkout that is not the connector's own. It
// removes only what lies in the server's checkout directory, and refuses any
// other checkout.
func (c *GitConnector) discardCheckout() error {
	if filepath.Dir(c.localPath) != forgeCheckoutRoot {
		return errForeignCheckout
	}
	root, err := os.OpenRoot(forgeCheckoutRoot)
	if err != nil {
		return err
	}
	defer root.Close()
	return root.RemoveAll(filepath.Base(c.localPath))
}

// ensureRepo clones or pulls the repository. It pulls only into a checkout of
// the connector's own repository.
func (c *GitConnector) ensureRepo(ctx context.Context) error {
	if err := c.validate(); err != nil {
		return err
	}

	if _, err := os.Stat(filepath.Join(c.localPath, ".git")); err == nil {
		own, err := c.ownOrigin(ctx)
		if err != nil {
			return err
		}
		if own {
			return c.pull(ctx)
		}
		if err := c.discardCheckout(); err != nil {
			return err
		}
	}

	// Clone. The "--" separator ensures the repo URL and local path are treated
	// as positional arguments, never options.
	args := []string{"clone"}
	if c.shallow {
		args = append(args, "--depth", "1", "--no-tags")
	}
	args = append(args, "--branch", c.branch, "--single-branch", "--", c.repoURL, c.localPath)
	cmd, err := c.remoteGitCommand(ctx, c.repoURL, args...)
	if err != nil {
		return err
	}
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("git clone: %s: %w", gitOutput(out, c.repoURL), err)
	}
	return nil
}

// pull brings the checkout up to date. The "--" separator ensures the remote
// and branch are treated as positional arguments, never options.
func (c *GitConnector) pull(ctx context.Context) error {
	cmd, err := c.remoteGitCommand(ctx, c.repoURL, "-C", c.localPath, "pull", "origin", "--", c.branch)
	if err != nil {
		return err
	}
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("git pull: %s: %w", gitOutput(out, c.repoURL), err)
	}
	return nil
}

// ensureFileConnector lazily initializes the internal file connector.
func (c *GitConnector) ensureFileConnector() error {
	if c.fileConnector != nil {
		return nil
	}
	fc, err := NewFileConnector(c.formatRegistry, map[string]string{
		"id":   c.id + "-files",
		"path": c.localPath,
	})
	if err != nil {
		return err
	}
	c.fileConnector = fc
	return nil
}

func (c *GitConnector) Fetch(ctx context.Context, opts platconn.FetchOptions) ([]*platconn.ContentItem, error) {
	if err := c.ensureRepo(ctx); err != nil {
		return nil, err
	}
	if err := c.ensureFileConnector(); err != nil {
		return nil, err
	}

	if len(opts.Paths) == 0 {
		// Discover files matching patterns.
		items, err := c.List(ctx)
		if err != nil {
			return nil, err
		}
		for _, item := range items {
			opts.Paths = append(opts.Paths, item.Path)
		}
	}

	return c.fileConnector.Fetch(ctx, opts)
}

func (c *GitConnector) Publish(ctx context.Context, items []*platconn.ContentItem, opts platconn.PublishOptions) error {
	if err := c.validate(); err != nil {
		return err
	}
	if err := c.ensureFileConnector(); err != nil {
		return err
	}
	// Vet the push target before anything is committed, so a refused remote
	// leaves the checkout untouched.
	if err := c.requireOwnOrigin(ctx); err != nil {
		return err
	}
	pushCmd, err := c.remoteGitCommand(ctx, c.repoURL, "-C", c.localPath, "push", "origin", "--", c.branch)
	if err != nil {
		return err
	}

	if err := c.fileConnector.Publish(ctx, items, opts); err != nil {
		return err
	}

	// Commit and push.
	message := opts.Message
	if message == "" {
		message = "Update translations"
	}

	// Stage all changes.
	addCmd := gitCommand(ctx, "-C", c.localPath, "add", "-A")
	if out, err := addCmd.CombinedOutput(); err != nil {
		return fmt.Errorf("git add: %s: %w", string(out), err)
	}

	// Commit. The "--" separator keeps the message bound to -m and prevents any
	// trailing positional argument from being parsed as an option. The
	// committer identity is explicit: the server has no global gitconfig, and
	// a commit without one fails outright.
	commitCmd := gitCommand(ctx, "-C", c.localPath,
		"-c", "user.name=Bowrain Bot", "-c", "user.email=bot@bowrain.cloud",
		"commit", "-m", message)
	if out, err := commitCmd.CombinedOutput(); err != nil {
		return fmt.Errorf("git commit: %s: %w", string(out), err)
	}

	// Push. If this fails, roll back the commit to avoid leaving the repo
	// in a dirty state with unpushed changes. The "--" separator ensures the
	// branch is treated as a positional refspec, never an option.
	if out, err := pushCmd.CombinedOutput(); err != nil {
		// Attempt to undo the commit while keeping the working tree intact.
		resetCmd := gitCommand(ctx, "-C", c.localPath, "reset", "--soft", "HEAD~1")
		if resetOut, resetErr := resetCmd.CombinedOutput(); resetErr != nil {
			return fmt.Errorf("git push: %s: %w (rollback also failed: %s: %w)", gitOutput(out, c.repoURL), err, string(resetOut), resetErr)
		}
		return fmt.Errorf("git push (rolled back commit): %s: %w", gitOutput(out, c.repoURL), err)
	}
	return nil
}

func (c *GitConnector) List(ctx context.Context) ([]*platconn.ContentItem, error) {
	if err := c.ensureRepo(ctx); err != nil {
		return nil, err
	}
	if err := c.ensureFileConnector(); err != nil {
		return nil, err
	}

	allItems, err := c.fileConnector.List(ctx)
	if err != nil {
		return nil, err
	}

	// Filter by glob patterns. Doublestar semantics: `**` spans directories
	// (including none), so `**/*.md` matches both a root README.md and a
	// deeply nested docs page. filepath.Match's single-segment `*` matched
	// neither, which made the default patterns miss all root-level and
	// deeply nested files.
	var filtered []*platconn.ContentItem
	for _, item := range allItems {
		if forge.MatchesContentPatterns(c.patterns, filepath.ToSlash(item.Path)) {
			filtered = append(filtered, item)
		}
	}
	return filtered, nil
}

func (c *GitConnector) Status(ctx context.Context) (*venueconn.SyncStatus, error) {
	items, err := c.List(ctx)
	if err != nil {
		return nil, err
	}
	return &venueconn.SyncStatus{
		ConnectorID: c.id,
		LastSync:    time.Now(),
		ItemCount:   len(items),
	}, nil
}
