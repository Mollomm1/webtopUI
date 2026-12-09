package egress

import (
	"archive/tar"
	"bufio"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"webtopui/internal/store"
)

// DefaultCategoryListURL is the UT1 blacklists archive of Université
// Toulouse Capitole (CC BY-SA 4.0).
const DefaultCategoryListURL = "https://dsi.ut-capitole.fr/blacklists/download/blacklists.tar.gz"

// Import limits.
const (
	maxArchiveBytes   = 300 << 20 // compressed download
	maxUnpackedBytes  = 3 << 30   // after gunzip
	maxImportDomains  = 30_000_000
	importHTTPTimeout = 30 * time.Minute
)

// Import states.
const (
	ImportIdle    = "idle"
	ImportRunning = "running"
	ImportDone    = "done"
	ImportFailed  = "failed"
)

// ImportStatus is the state of the category list import (WebCategoryImport).
type ImportStatus struct {
	State      string     `json:"state"`
	URL        string     `json:"url"`
	StartedAt  *time.Time `json:"started_at"`
	FinishedAt *time.Time `json:"finished_at"`
	Categories int        `json:"categories"`
	Domains    int64      `json:"domains"`
	Error      string     `json:"error"`
}

// ErrImportRunning refuses a second concurrent import.
var ErrImportRunning = errors.New("a category import is already running")

type importer struct {
	mu      sync.Mutex
	st      ImportStatus
	cats    atomic.Int64
	domains atomic.Int64
	running bool
}

// ImportStatus returns the state of the last import.
func (s *Service) ImportStatus() ImportStatus {
	s.imp.mu.Lock()
	defer s.imp.mu.Unlock()
	st := s.imp.st
	if st.State == "" {
		st.State = ImportIdle
	}
	if st.State == ImportRunning {
		st.Categories = int(s.imp.cats.Load())
		st.Domains = s.imp.domains.Load()
	}
	return st
}

// StartImport downloads a category list archive (UT1 layout:
// <root>/<category>/domains) in the background and replaces the imported
// categories with it (only those named in only, when set).
func (s *Service) StartImport(rawURL string, only []string) (ImportStatus, error) {
	if rawURL == "" {
		rawURL = DefaultCategoryListURL
	}
	u, err := url.Parse(rawURL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return ImportStatus{}, errors.New("must be an http or https URL")
	}
	if s.db == nil {
		return ImportStatus{}, errors.New("no database")
	}
	s.imp.mu.Lock()
	if s.imp.running {
		s.imp.mu.Unlock()
		return ImportStatus{}, ErrImportRunning
	}
	now := time.Now().UTC()
	s.imp.running = true
	s.imp.st = ImportStatus{State: ImportRunning, URL: rawURL, StartedAt: &now}
	s.imp.cats.Store(0)
	s.imp.domains.Store(0)
	s.imp.mu.Unlock()

	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		res, err := s.runImport(s.ctx, rawURL, only)
		end := time.Now().UTC()
		s.imp.mu.Lock()
		s.imp.running = false
		s.imp.st.FinishedAt = &end
		if err != nil {
			s.imp.st.State, s.imp.st.Error = ImportFailed, err.Error()
			s.imp.st.Categories, s.imp.st.Domains = int(s.imp.cats.Load()), s.imp.domains.Load()
			s.log.Warn("egress: category import failed", "url", rawURL, "err", err)
		} else {
			s.imp.st.State, s.imp.st.Categories, s.imp.st.Domains = ImportDone, res.Categories, res.Domains
			if len(res.Skipped) > 0 {
				s.imp.st.Error = "kept custom categories of the same name: " + strings.Join(res.Skipped, ", ")
			}
			s.log.Info("egress: categories imported", "url", rawURL, "categories", res.Categories,
				"domains", res.Domains, "took", end.Sub(*s.imp.st.StartedAt).Round(time.Second))
		}
		s.imp.mu.Unlock()
		s.Invalidate()
	}()
	return s.ImportStatus(), nil
}

func (s *Service) runImport(ctx context.Context, rawURL string, only []string) (*store.ImportResult, error) {
	dir := os.TempDir()
	if s.cfg.DataDir != "" {
		dir = filepath.Join(s.cfg.DataDir, "egress")
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return nil, err
		}
	}
	f, err := os.CreateTemp(dir, "categories-*.tar.gz")
	if err != nil {
		return nil, err
	}
	defer os.Remove(f.Name())
	defer f.Close()
	if err := download(ctx, rawURL, f); err != nil {
		return nil, err
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return nil, err
	}
	ar, err := newArchiveReader(f, only)
	if err != nil {
		return nil, err
	}
	ar.onCategory = func() { s.imp.cats.Add(1) }
	ar.onDomain = func() { s.imp.domains.Add(1) }
	scope := only
	if len(only) > 0 {
		scope = nil
		for n := range ar.only {
			scope = append(scope, n)
		}
	}
	return s.db.ReplaceListCategories(ctx, scope, categoryInfo, ar.Next)
}

func download(ctx context.Context, rawURL string, w io.Writer) error {
	hc := &http.Client{Timeout: importHTTPTimeout, Transport: &http.Transport{
		Proxy:                 http.ProxyFromEnvironment,
		TLSHandshakeTimeout:   20 * time.Second,
		ResponseHeaderTimeout: time.Minute,
	}}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", "webtopUI category import")
	resp, err := hc.Do(req)
	if err != nil {
		return fmt.Errorf("download: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("download: %s", resp.Status)
	}
	if resp.ContentLength > maxArchiveBytes {
		return fmt.Errorf("download: the archive is larger than %d MiB", maxArchiveBytes>>20)
	}
	n, err := io.Copy(w, io.LimitReader(resp.Body, maxArchiveBytes+1))
	if err != nil {
		return fmt.Errorf("download: %w", err)
	}
	if n > maxArchiveBytes {
		return fmt.Errorf("download: the archive is larger than %d MiB", maxArchiveBytes>>20)
	}
	return nil
}

// archiveReader streams (domain, category) rows out of a UT1-style
// .tar.gz: <root>/<category>/domains or <category>/domains. Other files
// (urls, usage, expressions), links and anything deeper are ignored.
type archiveReader struct {
	tr         *tar.Reader
	sc         *bufio.Scanner
	cat        string
	only       map[string]bool
	seen       map[string]bool
	n          int64
	onCategory func()
	onDomain   func()
}

func newArchiveReader(r io.Reader, only []string) (*archiveReader, error) {
	gz, err := gzip.NewReader(r)
	if err != nil {
		return nil, fmt.Errorf("not a .tar.gz archive: %w", err)
	}
	ar := &archiveReader{tr: tar.NewReader(&limitedReader{r: gz, n: maxUnpackedBytes}), seen: map[string]bool{},
		onCategory: func() {}, onDomain: func() {}}
	if len(only) > 0 {
		ar.only = map[string]bool{}
		for _, n := range only {
			ar.only[n] = true
		}
	}
	return ar, nil
}

type limitedReader struct {
	r io.Reader
	n int64
}

func (l *limitedReader) Read(p []byte) (int, error) {
	if l.n <= 0 {
		return 0, errors.New("the archive unpacks to more than 3 GiB")
	}
	if int64(len(p)) > l.n {
		p = p[:l.n]
	}
	n, err := l.r.Read(p)
	l.n -= int64(n)
	return n, err
}

// categoryOf returns the category of a domains file entry.
func categoryOf(h *tar.Header) (string, bool) {
	if h.Typeflag != tar.TypeReg {
		return "", false
	}
	parts := strings.Split(strings.TrimPrefix(path.Clean("/"+h.Name), "/"), "/")
	if len(parts) < 2 || len(parts) > 3 || parts[len(parts)-1] != "domains" {
		return "", false
	}
	c := strings.ToLower(parts[len(parts)-2])
	if !CategoryNameRe.MatchString(c) {
		return "", false
	}
	return c, true
}

// Next yields the next row (ok false at the end).
func (a *archiveReader) Next() (store.CategoryRow, bool, error) {
	for {
		if a.sc != nil {
			for a.sc.Scan() {
				d, ok := NormalizeCategoryDomain(a.sc.Text())
				if !ok {
					continue
				}
				if a.n++; a.n > maxImportDomains {
					return store.CategoryRow{}, false, fmt.Errorf("more than %d domains", maxImportDomains)
				}
				a.onDomain()
				return store.CategoryRow{Domain: d, Category: a.cat}, true, nil
			}
			if err := a.sc.Err(); err != nil {
				return store.CategoryRow{}, false, fmt.Errorf("%s/domains: %w", a.cat, err)
			}
			a.sc = nil
		}
		h, err := a.tr.Next()
		if errors.Is(err, io.EOF) {
			if len(a.seen) == 0 {
				return store.CategoryRow{}, false, errors.New("no <category>/domains files in the archive")
			}
			return store.CategoryRow{}, false, nil
		}
		if err != nil {
			return store.CategoryRow{}, false, fmt.Errorf("read the archive: %w", err)
		}
		c, ok := categoryOf(h)
		if !ok || (a.only != nil && !a.only[c]) {
			continue
		}
		if !a.seen[c] {
			a.seen[c] = true
			a.onCategory()
		}
		a.cat = c
		a.sc = bufio.NewScanner(a.tr)
		a.sc.Buffer(make([]byte, 64<<10), 1<<20)
	}
}

// categoryInfo labels the UT1 categories.
var categoryInfo = map[string]store.CategoryInfo{
	"ads":                      {Label: "Advertising"},
	"adult":                    {Label: "Adult content", Description: "Pornography and other adult sites"},
	"aggressive":               {Label: "Aggressive", Description: "Hate, violence and racism"},
	"agressif":                 {Label: "Aggressive", Description: "Hate, violence and racism"},
	"arjel":                    {Label: "Licensed online gambling (ARJEL)"},
	"associations_religieuses": {Label: "Religious associations"},
	"astrology":                {Label: "Astrology"},
	"audio-video":              {Label: "Audio and video"},
	"bank":                     {Label: "Banking"},
	"bitcoin":                  {Label: "Cryptocurrencies"},
	"blog":                     {Label: "Blogs"},
	"celebrity":                {Label: "Celebrities"},
	"chat":                     {Label: "Chat"},
	"child":                    {Label: "For children"},
	"cleaning":                 {Label: "System cleaning tools"},
	"cooking":                  {Label: "Cooking"},
	"cryptojacking":            {Label: "Cryptojacking", Description: "In-browser cryptocurrency mining"},
	"dangerous_material":       {Label: "Dangerous material"},
	"dating":                   {Label: "Dating"},
	"ddos":                     {Label: "DDoS services"},
	"dialer":                   {Label: "Dialers"},
	"doh":                      {Label: "DNS over HTTPS resolvers"},
	"download":                 {Label: "Downloads"},
	"drogue":                   {Label: "Drugs"},
	"drugs":                    {Label: "Drugs"},
	"dynamic-dns":              {Label: "Dynamic DNS"},
	"educational_games":        {Label: "Educational games"},
	"examen_pix":               {Label: "PIX exams"},
	"exceptions_liste_bu":      {Label: "University library exceptions"},
	"fakenews":                 {Label: "Fake news"},
	"filehosting":              {Label: "File hosting"},
	"financial":                {Label: "Finance"},
	"forums":                   {Label: "Forums"},
	"gambling":                 {Label: "Gambling"},
	"games":                    {Label: "Games"},
	"hacking":                  {Label: "Hacking"},
	"jobsearch":                {Label: "Job search"},
	"lingerie":                 {Label: "Lingerie"},
	"liste_blanche":            {Label: "Allow list (education)"},
	"liste_bu":                 {Label: "University library"},
	"malware":                  {Label: "Malware"},
	"manga":                    {Label: "Manga"},
	"marketingware":            {Label: "Marketing"},
	"mixed_adult":              {Label: "Mixed adult content"},
	"mobile-phone":             {Label: "Mobile phones"},
	"phishing":                 {Label: "Phishing"},
	"press":                    {Label: "News and press"},
	"publicite":                {Label: "Advertising"},
	"radio":                    {Label: "Radio"},
	"reaffected":               {Label: "Reassigned domains"},
	"redirector":               {Label: "Redirectors and anonymizers"},
	"remote-control":           {Label: "Remote control"},
	"sect":                     {Label: "Sects"},
	"sexual_education":         {Label: "Sex education"},
	"shopping":                 {Label: "Shopping"},
	"shortener":                {Label: "URL shorteners"},
	"social_networks":          {Label: "Social networks"},
	"special":                  {Label: "Special"},
	"sports":                   {Label: "Sports"},
	"stalkerware":              {Label: "Stalkerware"},
	"strict_redirector":        {Label: "Redirectors (strict)"},
	"strong_redirector":        {Label: "Redirectors (strong)"},
	"translation":              {Label: "Translation"},
	"tricheur":                 {Label: "Cheating"},
	"tricheur_pix":             {Label: "Cheating (PIX)"},
	"update":                   {Label: "Software updates"},
	"vpn":                      {Label: "VPN"},
	"warez":                    {Label: "Warez"},
	"webmail":                  {Label: "Webmail"},
}
