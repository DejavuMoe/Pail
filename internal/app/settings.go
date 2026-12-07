package app

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/DejavuMoe/Pail/internal/safepath"
	"github.com/DejavuMoe/Pail/internal/storage"
)

// Settings limits. There is deliberately no free-edition cap; the upper bounds
// only keep a typo from spawning thousands of goroutines.
const (
	minLimit      = 1
	maxLimit      = 64
	minPartMiB    = 5 // S3 minimum part size
	maxPartMiB    = 5120
	defaultLimit  = 8
	defaultWorker = 8
	defaultPart   = 16
)

// The length of the desktop app's list of recent operations. The upper bound
// keeps a typo from holding a million entries in memory.
const (
	MinRecentOps     = 1
	MaxRecentOps     = 1000
	DefaultRecentOps = 100
)

// DefaultSettings returns the settings used when settings.json does not exist.
//
// The default ConflictPolicy is "rename": it never overwrites data and never
// silently drops a transfer, so it is the safest choice when the user has not
// stated a preference. The UI offers the other policies per operation.
func DefaultSettings() Settings {
	return Settings{
		Theme:       "system",
		Limits:      Limits{Upload: defaultLimit, Download: defaultLimit, Other: defaultLimit},
		BulkWorkers: defaultWorker,
		PartSizeMiB: defaultPart,
		Conflict:    ConflictRename,

		SecretBackend:        SecretBackendKeyring,
		VaultAutoLockMinutes: 15,
		RecentOps:            DefaultRecentOps,
	}
}

// withDefaults fills zero values (fields absent from an older file) with defaults.
func (st Settings) withDefaults() Settings {
	d := DefaultSettings()
	if st.Theme == "" {
		st.Theme = d.Theme
	}
	if st.Limits.Upload == 0 {
		st.Limits.Upload = d.Limits.Upload
	}
	if st.Limits.Download == 0 {
		st.Limits.Download = d.Limits.Download
	}
	if st.Limits.Other == 0 {
		st.Limits.Other = d.Limits.Other
	}
	if st.BulkWorkers == 0 {
		st.BulkWorkers = d.BulkWorkers
	}
	if st.PartSizeMiB == 0 {
		st.PartSizeMiB = d.PartSizeMiB
	}
	if st.Conflict == "" {
		st.Conflict = d.Conflict
	}
	if st.SecretBackend == "" {
		st.SecretBackend = d.SecretBackend
	}
	if st.RecentOps == 0 {
		st.RecentOps = d.RecentOps
	}
	// VaultAutoLockMinutes: 0 means "never", so it is not defaulted here. A file
	// that predates the field keeps the default because load() decodes onto
	// DefaultSettings.
	return st
}

// validate checks a fully defaulted Settings.
func (st Settings) validate() error {
	switch st.Theme {
	case "system", "light", "dark":
	default:
		return fmt.Errorf("unknown theme %q", st.Theme)
	}
	for name, v := range map[string]int{"upload limit": st.Limits.Upload, "download limit": st.Limits.Download, "other limit": st.Limits.Other, "bulk workers": st.BulkWorkers} {
		if v < minLimit || v > maxLimit {
			return fmt.Errorf("%s must be between %d and %d", name, minLimit, maxLimit)
		}
	}
	if st.PartSizeMiB < minPartMiB || st.PartSizeMiB > maxPartMiB {
		return fmt.Errorf("part size must be between %d and %d MiB", minPartMiB, maxPartMiB)
	}
	if st.UploadKiBps < 0 || st.UploadKiBps > MaxBandwidthKiBps || st.DownloadKiBps < 0 || st.DownloadKiBps > MaxBandwidthKiBps {
		return fmt.Errorf("bandwidth limits must be between 0 (no limit) and %d KiB/s", MaxBandwidthKiBps)
	}
	if st.RecentOps < MinRecentOps || st.RecentOps > MaxRecentOps {
		return fmt.Errorf("recent operations must be between %d and %d", MinRecentOps, MaxRecentOps)
	}
	if !st.Conflict.Valid() {
		return fmt.Errorf("unknown conflict policy %q", st.Conflict)
	}
	switch st.SecretBackend {
	case SecretBackendKeyring, SecretBackendVault:
	default:
		return fmt.Errorf("unknown secret backend %q", st.SecretBackend)
	}
	if st.VaultAutoLockMinutes < 0 || st.VaultAutoLockMinutes > maxVaultAutoLockMinutes {
		return fmt.Errorf("vault auto-lock must be between 0 and %d minutes", maxVaultAutoLockMinutes)
	}
	if st.DefaultDownloadDir != "" && !filepath.IsAbs(st.DefaultDownloadDir) {
		return errors.New("default download directory must be an absolute path")
	}
	if pr := st.Proxy.Problem(false); pr != ProxyOK {
		return errors.New(proxyProblemText(pr))
	}
	if p := st.Updates.Policy; p != "" && !p.Valid() {
		return fmt.Errorf("unknown update policy %q", p)
	}
	if s := st.Updates.Source; s != "" && !s.Valid() {
		return fmt.Errorf("unknown update source %q", s)
	}
	if len(st.TableColumns.Order) > 64 || len(st.TableColumns.Widths) > 64 {
		return errors.New("too many table column entries")
	}
	for col, w := range st.TableColumns.Widths {
		if col == "" || w <= 0 || math.IsNaN(float64(w)) || math.IsInf(float64(w), 0) {
			return fmt.Errorf("invalid table column width for %q", col)
		}
	}
	return nil
}

func cloneTableColumns(l TableColumnLayout) TableColumnLayout {
	if l.IsZero() {
		return TableColumnLayout{}
	}
	var out TableColumnLayout
	if len(l.Order) > 0 {
		out.Order = slices.Clone(l.Order)
	}
	if len(l.Widths) > 0 {
		out.Widths = maps.Clone(l.Widths)
	}
	return out
}

// Settings returns the current settings.
func (s *Service) Settings() Settings {
	s.mu.Lock()
	st := s.settings
	s.mu.Unlock()
	st.TableColumns = cloneTableColumns(st.TableColumns)
	return st
}

// SaveSettings validates, persists and applies st. Limits take effect on the
// running queue immediately; lowering them never interrupts running tasks.
// Zero fields are replaced by their defaults.
func (s *Service) SaveSettings(st Settings) error {
	st = st.withDefaults()
	st.TableColumns = cloneTableColumns(st.TableColumns)
	if err := st.validate(); err != nil {
		return invalid("SaveSettings", "%v", err)
	}
	s.wmu.Lock()
	defer s.wmu.Unlock()
	var old Settings
	if _, err := s.writeSettingsLocked("SaveSettings", func(cur *Settings) {
		old = *cur
		// The secret backend changes only through SetSecretBackend (it migrates
		// the secrets); whatever the caller passes is replaced by the current value.
		st.SecretBackend = cur.SecretBackend
		st.Proxy = cur.Proxy                         // only SaveProxy changes it
		st.Updates.LastCheck = cur.Updates.LastCheck // only SetUpdateCheck changes it
		*cur = st
	}); err != nil {
		return err
	}
	s.setLimits(st.Limits)
	applyBandwidth(st)
	if old.HTTP1Only != st.HTTP1Only {
		s.mu.Lock()
		for _, r := range s.accounts {
			s.invalidateLocked(r.ID) // the next request connects anew
		}
		s.mu.Unlock()
	}
	if old.Limits != st.Limits {
		s.lgInfo("queue limits changed", "upload", st.Limits.Upload, "download", st.Limits.Download, "other", st.Limits.Other,
			"prev_upload", old.Limits.Upload, "prev_download", old.Limits.Download, "prev_other", old.Limits.Other)
	}
	s.applyLogging(st.LogToFile) // a log file that cannot be opened never fails the save
	return nil
}

// SetUpdateCheck records when the desktop app last checked for updates by
// itself (Settings.Updates.LastCheck), which the update policy counts from.
func (s *Service) SetUpdateCheck(t time.Time) error {
	s.wmu.Lock()
	defer s.wmu.Unlock()
	_, err := s.writeSettingsLocked("SetUpdateCheck", func(cur *Settings) {
		cur.Updates.LastCheck = t.UTC().Truncate(time.Second)
	})
	return err
}

// errBackendChanged is the message of the Conflict a settings or account
// write returns when another instance switched the secret backend.
const errBackendChanged = "the secret backend changed in another instance; reopen the application before changing settings, accounts or credentials"

// writeSettingsLocked is the only writer of settings.json. It applies mutate
// to a copy of the current settings, writes the result and makes it current.
// It re-reads settings.json first: when another instance (the command line)
// switched the secret backend since this one loaded it, writing this copy
// would put the old backend back and strand every secret, so it refuses with
// Conflict and writes nothing. Caller holds wmu (and may hold backendMu);
// Service.mu is not held across the disk I/O.
func (s *Service) writeSettingsLocked(op string, mutate func(*Settings)) (Settings, error) {
	disk := DefaultSettings()
	if _, err := readJSON(s.path("settings.json"), &disk); err != nil {
		return Settings{}, classify(op, err)
	}
	s.mu.Lock()
	st := s.settings
	s.mu.Unlock()
	st.TableColumns = cloneTableColumns(st.TableColumns)
	if disk.withDefaults().SecretBackend != st.SecretBackend {
		return Settings{}, &OpError{Op: op, Kind: ErrConflict, Message: errBackendChanged}
	}
	mutate(&st)
	st.TableColumns = cloneTableColumns(st.TableColumns)
	if err := writeJSONAtomicRetry(s.path("settings.json"), st); err != nil {
		return Settings{}, classify(op, err)
	}
	s.mu.Lock()
	s.settings = st
	s.mu.Unlock()
	st.TableColumns = cloneTableColumns(st.TableColumns)
	return st, nil
}

// MaxBandwidthKiBps is the highest bandwidth limit (about 10 GB/s).
const MaxBandwidthKiBps = 10_000_000

// applyBandwidth hands the limits to the transport, which every account shares.
func applyBandwidth(st Settings) {
	storage.SetBandwidth(int64(st.UploadKiBps)<<10, int64(st.DownloadKiBps)<<10)
}

// ---- atomic JSON files ----------------------------------------------------------

// writeJSONAtomic writes v as indented JSON to path: temp file in the same
// directory, fsync, rename over the target, permissions 0600. A crash leaves
// either the old or the new file, never a partial one.
func writeJSONAtomic(path string, v any) (err error) {
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, filepath.Base(path)+".*.tmp")
	if err != nil {
		return err
	}
	tmp := f.Name()
	defer func() {
		if err != nil {
			f.Close()
			os.Remove(tmp)
		}
	}()
	if err = f.Chmod(0o600); err != nil && !isChmodUnsupported(err) {
		return err
	}
	err = nil
	if _, err = f.Write(data); err != nil {
		return err
	}
	if err = f.Sync(); err != nil {
		return err
	}
	if err = f.Close(); err != nil {
		return err
	}
	if err = os.Rename(tmp, path); err != nil {
		return err
	}
	safepath.SyncDir(dir)
	return nil
}

// readJSON loads path into v. A missing file reports found=false and leaves v
// untouched (callers then use defaults). Unreadable or corrupt content is an
// error: a damaged file must never be silently replaced by defaults.
func readJSON(path string, v any) (found bool, err error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if err := json.Unmarshal(data, v); err != nil {
		return true, fmt.Errorf("%s is corrupt (fix or remove it): %w", filepath.Base(path), err)
	}
	return true, nil
}

func isChmodUnsupported(err error) bool {
	return errors.Is(err, errors.ErrUnsupported)
}
