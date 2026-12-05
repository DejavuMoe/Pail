package clicmd

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"sort"
	"strings"
	"time"

	"github.com/DejavuMoe/Pail/internal/app"
	"github.com/DejavuMoe/Pail/internal/buildstamp"
)

// version is stamped at release time (internal/buildstamp).
var version = buildstamp.Version()

// Exit codes.
const (
	exitOK        = 0
	exitFailure   = 1
	exitUsage     = 2
	exitPartial   = 3
	exitInterrupt = 130
)

// IO is the process environment of one CLI run; tests inject their own.
type IO struct {
	Stdin     io.Reader
	Stdout    io.Writer
	Stderr    io.Writer
	StdinTTY  bool
	StderrTTY bool
	Keyring   app.Keyring // nil = OS keyring
	// ReadPassword prompts on the terminal without echo; nil when there is no
	// terminal on stdin (then --vault-password-stdin is the only way).
	ReadPassword func(prompt string) (string, error)
}

// usageError is invalid input; it exits with code 2.
type usageError struct{ msg string }

func (e *usageError) Error() string { return e.msg }

func usagef(format string, a ...any) error { return &usageError{fmt.Sprintf(format, a...)} }

// exitErr ends the run with code. msg may be empty when everything was already printed.
type exitErr struct {
	code int
	msg  string
}

func (e *exitErr) Error() string { return e.msg }

type globals struct {
	account, configDir string
	json, quiet, yes   bool
	timeout            time.Duration
	// vaultPasswordStdin reads the vault master password from the first line
	// of stdin. There is deliberately no flag or variable that carries the
	// password itself.
	vaultPasswordStdin bool
}

func (g *globals) register(fs *flag.FlagSet) {
	fs.StringVar(&g.account, "account", g.account, "account name or ID (default: the only account)")
	fs.StringVar(&g.configDir, "config-dir", g.configDir, "configuration directory (default: the desktop app's)")
	fs.BoolVar(&g.json, "json", g.json, "machine-readable output (newline-delimited JSON)")
	fs.BoolVar(&g.quiet, "quiet", g.quiet, "no progress or per-item lines on stderr")
	fs.BoolVar(&g.yes, "yes", g.yes, "assume yes for confirmations")
	fs.DurationVar(&g.timeout, "timeout", g.timeout, "abort the command after this long (0 = no limit)")
	fs.BoolVar(&g.vaultPasswordStdin, "vault-password-stdin", g.vaultPasswordStdin, "read the encrypted vault's master password from the first line of stdin")
}

type cli struct {
	io        IO
	g         globals
	svc       *app.Service
	acct      *app.Account
	in        *bufio.Reader
	enc       *json.Encoder
	outputErr error
}

type runner func(ctx context.Context, pos []string) error

type command struct {
	name, synopsis, desc string
	needAccount          bool
	setup                func(c *cli, fs *flag.FlagSet) runner
}

var commands []command

func init() {
	commands = []command{
		{"accounts", "accounts", "list configured accounts", false, setupAccounts},
		{"account", "account ls\naccount profiles\naccount show [NAME]\naccount add NAME [--provider aws|s3] [--endpoint URL] [--region R] [--path-style] [--credentials static|profile|default|anonymous] [--access-key-id ID] [--profile P] [--role-arn ARN] [--external-id ID] [--role-session-name N] [--insecure-skip-verify] [--checksum-mode M] [--requester-pays] [--proxy URL|direct] [--cdn-url URL] [--cdn-bucket B] [--bucket B[/folder/]] [--secret-stdin] [--ask-session-token] [--no-test]\naccount edit [NAME] [--rename NEW] [account flags as for add] [--set-secret [--secret-stdin]]\naccount test [NAME]\naccount rm [NAME]",
			"add, change, test and remove accounts", false, setupAccount},
		{"vault", "vault status [--vault-password-stdin]\nvault init\nvault unlock\nvault lock\nvault passwd [--new-vault-password-stdin]\nvault backend keychain|vault\nvault reset",
			"manage the secret backend and the encrypted vault", false, setupVault},
		{"bucket", "bucket alias s3://bucket [NAME | --clear]", "show, set or clear a bucket's display name", true, setupBucket},
		{"buckets", "buckets", "list buckets with their region", true, setupBuckets},
		{"ls", "ls [s3://bucket/prefix/] [-r]", "list objects", true, setupLs},
		{"cp", "cp SRC DST [-r] [--conflict P] [--decode M]", "copy local<->S3 or within S3", true, setupCp},
		{"mv", "mv s3://SRC s3://DST [-r] [--conflict P]", "move objects within S3", true, setupMv},
		{"rm", "rm s3://bucket/key [-r] [--versions]", "delete objects", true, setupRm},
		{"mb", "mb s3://bucket [--region R] [--object-lock]", "create a bucket", true, setupMb},
		{"rb", "rb s3://bucket", "delete an empty bucket", true, setupRb},
		{"presign", "presign s3://bucket/key [--expires 1h] [--method GET|PUT] [--version-id V]", "create a presigned URL", true, setupPresign},
		{"url", "url s3://bucket/key [--kind cdn|public]", "print the CDN or public URL of an object", true, setupURL},
		{"versions", "versions s3://bucket/prefix/", "list versions and delete markers", true, setupVersions},
		{"restore", "restore s3://bucket/key --version-id V\nrestore s3://bucket/key --deleted\nrestore s3://bucket/prefix/ --deleted -r", "restore a version or deleted objects", true, setupRestore},
		{"stat", "stat s3://bucket/key [--version-id V]", "show the properties of an object", true, setupStat},
		{"cat", "cat s3://bucket/key [--version-id V]", "write an object to stdout", true, setupCat},
		{"mkdir", "mkdir s3://bucket/prefix/", "create a folder placeholder", true, setupMkdir},
		{"du", "du s3://bucket[/prefix/]", "total size of the objects below a prefix", true, setupDu},
		{"tags", "tags get s3://bucket/key [--version-id V]\ntags set s3://bucket/key K=V... [--merge] [--version-id V]\ntags set s3://bucket/key --clear", "read or replace object tags", true, setupTags},
		{"acl", "acl get s3://bucket/key [--version-id V]\nacl set s3://bucket/key CANNED [--version-id V]", "read or set an object's ACL", true, setupACL},
		{"props", "props get s3://bucket/key\nprops set s3://bucket/key [--content-type T] [--cache-control V] [--content-disposition V] [--content-encoding V] [--content-language V] [--expires DATE] [--metadata K=V] [--delete-header NAME] [--delete-metadata K] [-r]", "show or change object properties", true, setupProps},
		{"storage-class", "storage-class s3://bucket/key CLASS [-r]", "change the storage class of objects", true, setupStorageClass},
		{"archive-restore", "archive-restore s3://bucket/key [-r] [--days N] [--tier standard|bulk|expedited]", "restore objects from Glacier Flexible Retrieval or Deep Archive for N days", true, setupArchiveRestore},
		{"multipart", "multipart ls s3://bucket[/prefix/]\nmultipart abort s3://bucket[/prefix/] [--older-than D]", "list or abort unfinished multipart uploads", true, setupMultipart},
		{"cloudfront", "cloudfront ls [--bucket B]\ncloudfront invalidate DISTRIBUTION PATH...", "list CloudFront distributions or invalidate paths (AWS accounts)", true, setupCloudFront},
		{"settings", "settings get [KEY]\nsettings set KEY VALUE", "read or change the settings shared with the desktop app", false, setupSettings},
		{"update", "update [--check]", "check for and install a newer version of Pail (the desktop app and this command)", false, setupUpdate},
		{"sync", "sync LOCAL s3://b/prefix/ | s3://b/prefix/ LOCAL | --job NAME\nsync job ls\nsync job add NAME LOCAL s3://b/prefix/ | s3://b/prefix/ LOCAL [--mode M] [--compare C] [--exclude GLOB] [--no-rules]\nsync job rm NAME", "one-way synchronisation and saved jobs", false, setupSync},
	}
}

func (c *cli) usage(w io.Writer) {
	fmt.Fprintln(w, "usage: pail [global flags] COMMAND [flags] [args]")
	fmt.Fprintln(w, "\ncommands:")
	for _, cm := range commands {
		fmt.Fprintf(w, "  %-14s %s\n", cm.name, cm.desc)
	}
	fmt.Fprintf(w, "  %-14s %s\n", "version", "print the version")
	fmt.Fprintln(w, "\nglobal flags (accepted before or after the command):")
	fs := flag.NewFlagSet("", flag.ContinueOnError)
	fs.SetOutput(w)
	(&globals{}).register(fs)
	fs.PrintDefaults()
	fmt.Fprintln(w, "\nexit codes: 0 ok, 1 failure, 2 usage or missing confirmation, 3 partial failure, 130 interrupted")
	fmt.Fprintln(w, "S3 paths are written s3://bucket/key-or-prefix/ ; anything else is a local path.")
}

// run executes one CLI invocation and returns the process exit code.
func run(ctx context.Context, args []string, io IO) int {
	if io.Stdin == nil {
		io.Stdin = strings.NewReader("")
	}
	c := &cli{io: io}
	c.in = bufio.NewReader(io.Stdin)
	c.enc = json.NewEncoder(io.Stdout)
	c.enc.SetEscapeHTML(false)
	err := c.dispatch(ctx, args)
	if c.svc != nil {
		sctx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
		c.warnShutdown(c.svc.Shutdown(sctx))
		cancel()
	}
	code := c.report(err)
	if c.outputErr != nil {
		fmt.Fprintln(c.io.Stderr, "pail: write JSON output:", c.outputErr)
		if code == exitOK {
			return exitFailure
		}
	}
	return code
}

// shutdownTimeout is how long run waits for running tasks to finish after the
// command ended or was interrupted.
var shutdownTimeout = 10 * time.Second

// warnShutdown tells the user when cleanup did not finish: a multipart upload
// that was still running cannot be aborted by then and stays on the service.
func (c *cli) warnShutdown(err error) {
	if err == nil {
		return
	}
	fmt.Fprintf(c.io.Stderr, "pail: warning: cleanup did not finish (%v); unfinished multipart uploads may remain on the service: list them with `pail multipart ls s3://BUCKET` and remove them with `pail multipart abort s3://BUCKET`\n", err)
}

func (c *cli) report(err error) int {
	if err == nil {
		return exitOK
	}
	var ee *exitErr
	if errors.As(err, &ee) {
		if ee.msg != "" {
			c.fail(ee.msg, "", ee.code)
		}
		return ee.code
	}
	var ue *usageError
	if errors.As(err, &ue) {
		c.fail(ue.msg, "usage", exitUsage)
		return exitUsage
	}
	if errors.Is(err, flag.ErrHelp) {
		return exitOK
	}
	var oe *app.OpError
	if errors.As(err, &oe) {
		code := exitFailure
		if oe.Kind == app.ErrInvalid || oe.Kind == app.ErrLocked {
			code = exitUsage
		}
		if oe.Kind == app.ErrCanceled {
			code = exitInterrupt
		}
		c.fail(kindName(oe.Kind)+": "+oe.Error(), kindName(oe.Kind), code)
		return code
	}
	if errors.Is(err, context.Canceled) {
		c.fail("interrupted", "canceled", exitInterrupt)
		return exitInterrupt
	}
	if errors.Is(err, context.DeadlineExceeded) {
		c.fail("timed out", "timeout", exitFailure)
		return exitFailure
	}
	c.fail(err.Error(), "other", exitFailure)
	return exitFailure
}

func (c *cli) fail(msg, kind string, code int) {
	if c.g.json {
		c.emit(map[string]any{"type": "error", "kind": kind, "message": msg, "exitCode": code})
	}
	fmt.Fprintln(c.io.Stderr, "pail: "+msg)
}

// kindName is the OpError kind in human words.
func kindName(k app.ErrKind) string {
	switch k {
	case app.ErrNotFound:
		return "not found"
	case app.ErrAccessDenied:
		return "access denied"
	case app.ErrUnsupported:
		return "not supported by this provider"
	case app.ErrConflict:
		return "conflict (the target already exists or changed)"
	case app.ErrNetwork:
		return "network error"
	case app.ErrCanceled:
		return "canceled"
	case app.ErrInvalid:
		return "invalid input"
	case app.ErrLocked:
		return "locked"
	}
	return "error"
}

func (c *cli) emit(v any) {
	if c.outputErr == nil {
		c.outputErr = c.enc.Encode(v)
	}
}

func (c *cli) infof(format string, a ...any) {
	if !c.g.quiet {
		fmt.Fprintf(c.io.Stderr, format+"\n", a...)
	}
}

// parseInterspersed parses flags that may appear before, between and after
// positional arguments.
func parseInterspersed(fs *flag.FlagSet, args []string) ([]string, error) {
	var pos []string
	for len(args) > 0 {
		arg := args[0]
		if arg == "--" {
			return append(pos, args[1:]...), nil
		}
		if len(arg) < 2 || arg[0] != '-' {
			pos = append(pos, arg)
			args = args[1:]
			continue
		}
		n := 1
		name := strings.TrimPrefix(strings.TrimPrefix(arg, "-"), "-")
		if f := fs.Lookup(name); f != nil {
			boolean, ok := f.Value.(interface{ IsBoolFlag() bool })
			if !ok || !boolean.IsBoolFlag() {
				n = min(2, len(args)) // A flag value may itself be "--".
			}
		}
		if err := fs.Parse(args[:n]); err != nil {
			if errors.Is(err, flag.ErrHelp) {
				return nil, err
			}
			return nil, usagef("%v", err)
		}
		args = args[n:]
	}
	return pos, nil
}

func (c *cli) dispatch(ctx context.Context, args []string) error {
	top := flag.NewFlagSet("pail", flag.ContinueOnError)
	top.SetOutput(io.Discard)
	c.g.register(top)
	if err := top.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			c.usage(c.io.Stdout)
			return nil
		}
		return usagef("%v", err)
	}
	rest := top.Args()
	if len(rest) == 0 {
		c.usage(c.io.Stderr)
		return usagef("no command given")
	}
	if rest[0] == "help" {
		if len(rest) == 1 {
			c.usage(c.io.Stdout)
			return nil
		}
		return c.commandHelp(rest[1])
	}
	if rest[0] == "version" {
		fmt.Fprintln(c.io.Stdout, "pail", version)
		return nil
	}
	cm := findCommand(rest[0])
	if cm == nil {
		return usagef("unknown command %q (run pail help)", rest[0])
	}
	fs := flag.NewFlagSet(cm.name, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	c.g.register(fs)
	rn := cm.setup(c, fs)
	pos, err := parseInterspersed(fs, rest[1:])
	if err != nil {
		if errors.Is(err, flag.ErrHelp) {
			c.printHelp(cm, fs)
			return nil
		}
		return err
	}
	if c.g.timeout < 0 {
		return usagef("--timeout must not be negative")
	}
	if c.g.timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, c.g.timeout)
		defer cancel()
	}
	svc, err := app.New(app.Options{ConfigDir: c.g.configDir, Keyring: c.io.Keyring})
	if err != nil {
		return err
	}
	c.svc = svc
	if cm.needAccount {
		if err := c.resolveAccount(); err != nil {
			return err
		}
	}
	// These commands decide for themselves when they need the vault: sync
	// selects its saved job's account first, the others mostly edit
	// configuration that is not encrypted.
	if !selfUnlocking[cm.name] && c.needsVault(cm.name) {
		if err := c.unlockVault(); err != nil {
			return err
		}
	}
	return rn(ctx, pos)
}

// selfUnlocking lists the commands that never get the automatic vault unlock.
var selfUnlocking = map[string]bool{"vault": true, "sync": true, "account": true, "bucket": true, "settings": true, "update": true}

func findCommand(name string) *command {
	for i := range commands {
		if commands[i].name == name {
			return &commands[i]
		}
	}
	return nil
}

// printHelp writes the synopsis lines, the description and the flags of cm.
func (c *cli) printHelp(cm *command, fs *flag.FlagSet) {
	out := c.io.Stdout
	for i, line := range strings.Split(cm.synopsis, "\n") {
		lead := "usage: "
		if i > 0 {
			lead = "       "
		}
		fmt.Fprintf(out, "%spail %s\n", lead, line)
	}
	fmt.Fprintf(out, "\n%s\n\nflags:\n", cm.desc)
	fs.SetOutput(out)
	fs.PrintDefaults()
}

// commandHelp implements "pail help COMMAND".
func (c *cli) commandHelp(name string) error {
	if name == "version" {
		fmt.Fprintln(c.io.Stdout, "usage: pail version\n\nprint the version")
		return nil
	}
	cm := findCommand(name)
	if cm == nil {
		return usagef("unknown command %q (run pail help)", name)
	}
	fs := flag.NewFlagSet(cm.name, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	c.g.register(fs)
	cm.setup(c, fs) // registers the command's flags; nothing runs
	c.printHelp(cm, fs)
	return nil
}

func (c *cli) resolveAccount() error {
	accts := c.svc.Accounts()
	list := func() string {
		names := make([]string, len(accts))
		for i, a := range accts {
			names[i] = fmt.Sprintf("%s (%s)", a.Name, a.ID)
		}
		sort.Strings(names)
		return strings.Join(names, ", ")
	}
	if len(accts) == 0 {
		return usagef("no accounts are configured; add one with pail account add or in the Pail desktop app")
	}
	if c.g.account == "" {
		if len(accts) == 1 {
			c.acct = &accts[0]
			return nil
		}
		return usagef("several accounts exist; choose one with --account: %s", list())
	}
	for i := range accts {
		if accts[i].ID == c.g.account {
			c.acct = &accts[i]
			return nil
		}
	}
	var hit []int
	for i := range accts {
		if strings.EqualFold(accts[i].Name, c.g.account) {
			hit = append(hit, i)
		}
	}
	if len(hit) == 1 {
		c.acct = &accts[hit[0]]
		return nil
	}
	if len(hit) > 1 {
		return usagef("account name %q is ambiguous; use the ID: %s", c.g.account, list())
	}
	return usagef("no account %q; available: %s", c.g.account, list())
}

func (c *cli) loc(bucket, prefix string) app.Location {
	return app.Location{AccountID: c.acct.ID, Bucket: bucket, Prefix: prefix}
}

// ---- paths -------------------------------------------------------------

type s3Path struct{ Bucket, Key string }

func isS3(p string) bool { return len(p) >= 5 && strings.EqualFold(p[:5], "s3://") }

func parseS3(p string) (s3Path, error) {
	if !isS3(p) {
		return s3Path{}, usagef("%q is not an S3 path (expected s3://bucket/key)", p)
	}
	rest := p[5:]
	b, k, _ := strings.Cut(rest, "/")
	if b == "" {
		return s3Path{}, usagef("%q has no bucket name", p)
	}
	return s3Path{b, k}, nil
}

func (p s3Path) String() string { return "s3://" + p.Bucket + "/" + p.Key }

// folderPrefix turns a key into a prefix: "" stays, otherwise a trailing "/" is ensured.
func folderPrefix(key string) string {
	if key == "" || strings.HasSuffix(key, "/") {
		return key
	}
	return key + "/"
}

// parentPrefix is the folder part of key ("a/b/c" -> "a/b/", "a/b/" -> "a/").
func parentPrefix(key string) string {
	k := strings.TrimSuffix(key, "/")
	i := strings.LastIndexByte(k, '/')
	if i < 0 {
		return ""
	}
	return k[:i+1]
}

// selectionFor builds the Selection of a path. With recursive, the key is a
// folder (or the whole bucket); without it, it must name one object.
func (c *cli) selectionFor(p s3Path, recursive bool) (app.Selection, error) {
	if recursive {
		if p.Key == "" {
			return app.Selection{Location: c.loc(p.Bucket, ""), All: true}, nil
		}
		f := folderPrefix(p.Key)
		return app.Selection{Location: c.loc(p.Bucket, parentPrefix(f)), Keys: []string{f}}, nil
	}
	if p.Key == "" || strings.HasSuffix(p.Key, "/") {
		return app.Selection{}, usagef("%s is a prefix; add -r to act on everything below it", p)
	}
	return app.Selection{Location: c.loc(p.Bucket, parentPrefix(p.Key)), Keys: []string{p.Key}}, nil
}

func parseConflict(s string) (app.ConflictPolicy, error) {
	p := app.ConflictPolicy(s)
	if s != "" && !p.Valid() {
		return "", usagef("--conflict must be skip, overwrite, rename, newer or different_size, not %q", s)
	}
	return p, nil
}

// ---- output helpers -----------------------------------------------------

func humanSize(n int64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	div, exp := int64(unit), 0
	for m := n / unit; m >= unit && exp < 5; m /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %ciB", float64(n)/float64(div), "KMGTPE"[exp])
}

func fmtTime(t time.Time) string {
	if t.IsZero() {
		return "-"
	}
	return t.UTC().Format("2006-01-02 15:04:05")
}

func fmtEstimate(e app.Estimate) string {
	n := fmt.Sprint(e.Objects)
	if e.Truncated {
		n += "+ (counting stopped)"
	}
	return fmt.Sprintf("%s objects, %s", n, humanSize(e.Bytes))
}

// confirm prints the scope and asks for approval. Without a terminal it
// requires --yes.
func (c *cli) confirm(scope []string) error { return c.confirmTyped(scope, "") }

// confirmTyped is confirm; with word set, the terminal prompt asks the user to
// type that word instead of answering y/N (used for irreversible resets).
func (c *cli) confirmTyped(scope []string, word string) error {
	lines := scope
	if c.acct != nil {
		lines = append([]string{"Account: " + c.acct.Name + " (" + c.acct.ID + ")"}, scope...)
	}
	if !(c.g.quiet && c.g.yes) {
		for _, l := range lines {
			fmt.Fprintln(c.io.Stderr, l)
		}
	}
	if c.g.yes {
		return nil
	}
	if !c.io.StdinTTY {
		return usagef("confirmation required: stdin is not a terminal; re-run with --yes to proceed")
	}
	if word != "" {
		fmt.Fprintf(c.io.Stderr, "Type %s to proceed: ", word)
		line, _ := c.in.ReadString('\n')
		if strings.TrimSpace(line) == word {
			return nil
		}
		return &exitErr{exitFailure, "aborted: nothing was changed"}
	}
	fmt.Fprint(c.io.Stderr, "Proceed? [y/N] ")
	line, _ := c.in.ReadString('\n')
	switch strings.ToLower(strings.TrimSpace(line)) {
	case "y", "yes":
		return nil
	}
	return &exitErr{exitFailure, "aborted: nothing was changed"}
}
