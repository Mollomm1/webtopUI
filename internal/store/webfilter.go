package store

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

// ---- web filter policies (ADR 0018) ----

// WebFilter is a web filter policy. Domain rules are stored normalized
// (lowercase, punycode, no scheme or port); see egress.NormalizeRule.
type WebFilter struct {
	ID               string    `json:"id"`
	Name             string    `json:"name"`
	Description      string    `json:"description"`
	DefaultAction    string    `json:"default_action"` // allow | deny
	AllowDomains     []string  `json:"allow_domains"`
	DenyDomains      []string  `json:"deny_domains"`
	Categories       []string  `json:"categories"`
	SafeSearch       bool      `json:"safe_search"`
	InspectTLS       bool      `json:"inspect_tls"`
	TLSBypassDomains []string  `json:"tls_bypass_domains"`
	AllowedNetworks  []string  `json:"allowed_networks"`
	LogAllowed       bool      `json:"log_allowed"`
	BlockMessage     string    `json:"block_message"`
	CreatedAt        time.Time `json:"created_at"`
	UpdatedAt        time.Time `json:"updated_at"`
}

const webFilterCols = `id, name, description, default_action, allow_domains, deny_domains, categories, safe_search,
	inspect_tls, tls_bypass_domains, allowed_networks, log_allowed, block_message, created_at, updated_at`

func scanWebFilter(r pgx.Row) (*WebFilter, error) {
	var f WebFilter
	if err := r.Scan(&f.ID, &f.Name, &f.Description, &f.DefaultAction, &f.AllowDomains, &f.DenyDomains, &f.Categories,
		&f.SafeSearch, &f.InspectTLS, &f.TLSBypassDomains, &f.AllowedNetworks, &f.LogAllowed, &f.BlockMessage,
		&f.CreatedAt, &f.UpdatedAt); err != nil {
		return nil, mapErr(err)
	}
	f.nonNil()
	return &f, nil
}

func (f *WebFilter) nonNil() {
	for _, p := range []*[]string{&f.AllowDomains, &f.DenyDomains, &f.Categories, &f.TLSBypassDomains, &f.AllowedNetworks} {
		if *p == nil {
			*p = []string{}
		}
	}
}

func (s *Store) ListWebFilters(ctx context.Context) ([]*WebFilter, error) {
	rows, err := s.pool.Query(ctx, `select `+webFilterCols+` from web_filter_policies order by lower(name)`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*WebFilter{}
	for rows.Next() {
		f, err := scanWebFilter(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, f)
	}
	return out, rows.Err()
}

func (s *Store) GetWebFilter(ctx context.Context, id string) (*WebFilter, error) {
	return scanWebFilter(s.pool.QueryRow(ctx, `select `+webFilterCols+` from web_filter_policies where id=$1`, id))
}

// CreateWebFilter inserts f; a name already used (case-insensitive) is ErrConflict.
func (s *Store) CreateWebFilter(ctx context.Context, f *WebFilter) (*WebFilter, error) {
	f.nonNil()
	return scanWebFilter(s.pool.QueryRow(ctx, `insert into web_filter_policies (name, description, default_action,
		allow_domains, deny_domains, categories, safe_search, inspect_tls, tls_bypass_domains, allowed_networks,
		log_allowed, block_message) values ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12) returning `+webFilterCols,
		f.Name, f.Description, f.DefaultAction, f.AllowDomains, f.DenyDomains, f.Categories, f.SafeSearch, f.InspectTLS,
		f.TLSBypassDomains, f.AllowedNetworks, f.LogAllowed, f.BlockMessage))
}

// UpdateWebFilter stores every field of f.
func (s *Store) UpdateWebFilter(ctx context.Context, f *WebFilter) (*WebFilter, error) {
	f.nonNil()
	return scanWebFilter(s.pool.QueryRow(ctx, `update web_filter_policies set name=$2, description=$3, default_action=$4,
		allow_domains=$5, deny_domains=$6, categories=$7, safe_search=$8, inspect_tls=$9, tls_bypass_domains=$10,
		allowed_networks=$11, log_allowed=$12, block_message=$13, updated_at=now() where id=$1 returning `+webFilterCols,
		f.ID, f.Name, f.Description, f.DefaultAction, f.AllowDomains, f.DenyDomains, f.Categories, f.SafeSearch,
		f.InspectTLS, f.TLSBypassDomains, f.AllowedNetworks, f.LogAllowed, f.BlockMessage))
}

func (s *Store) DeleteWebFilter(ctx context.Context, id string) error {
	ct, err := s.pool.Exec(ctx, `delete from web_filter_policies where id=$1`, id)
	if err != nil {
		return mapErr(err)
	}
	if ct.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// WebFilterInUse reports whether system, group or workspace settings select
// the policy, or a session that is not terminated runs with it.
func (s *Store) WebFilterInUse(ctx context.Context, id string) (bool, error) {
	var used bool
	err := s.pool.QueryRow(ctx, `select
		exists(select 1 from system_settings where key='web_filter' and value #>> '{}' = $1)
		or exists(select 1 from groups where settings->>'web_filter' = $1)
		or exists(select 1 from workspaces where settings->>'web_filter' = $1)
		or exists(select 1 from sessions where web_filter_id::text = $1 and state <> 'terminated')`, id).Scan(&used)
	return used, mapErr(err)
}

// ---- web categories ----

// Category sources.
const (
	CategoryList   = "list"   // imported from a category list archive
	CategoryCustom = "custom" // edited in the console
)

// WebCategory is a named set of domains filter policies can block.
type WebCategory struct {
	Name        string    `json:"name"`
	Label       string    `json:"label"`
	Description string    `json:"description"`
	Source      string    `json:"source"`
	DomainCount int       `json:"domain_count"`
	UpdatedAt   time.Time `json:"updated_at"`
}

const webCategoryCols = `name, label, description, source, domain_count, updated_at`

func scanWebCategory(r pgx.Row) (*WebCategory, error) {
	var c WebCategory
	if err := r.Scan(&c.Name, &c.Label, &c.Description, &c.Source, &c.DomainCount, &c.UpdatedAt); err != nil {
		return nil, mapErr(err)
	}
	return &c, nil
}

func (s *Store) ListWebCategories(ctx context.Context) ([]*WebCategory, error) {
	rows, err := s.pool.Query(ctx, `select `+webCategoryCols+` from web_categories order by name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*WebCategory{}
	for rows.Next() {
		c, err := scanWebCategory(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// MissingWebCategories returns the names that are not categories.
func (s *Store) MissingWebCategories(ctx context.Context, names []string) ([]string, error) {
	if len(names) == 0 {
		return nil, nil
	}
	rows, err := s.pool.Query(ctx, `select n from unnest($1::text[]) n
		where not exists (select 1 from web_categories c where c.name = n) order by n`, names)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[string])
}

// GetWebCategory returns a category and up to limit of its domains (those
// containing q when q is set), in alphabetical order.
func (s *Store) GetWebCategory(ctx context.Context, name, q string, limit int) (*WebCategory, []string, error) {
	c, err := scanWebCategory(s.pool.QueryRow(ctx, `select `+webCategoryCols+` from web_categories where name=$1`, name))
	if err != nil {
		return nil, nil, err
	}
	q = strings.ToLower(strings.TrimSpace(q))
	var rows pgx.Rows
	if q == "" {
		rows, err = s.pool.Query(ctx, `select domain from web_category_domains where category=$1 order by domain limit $2`,
			name, limit)
	} else {
		rows, err = s.pool.Query(ctx, `select domain from web_category_domains where category=$1 and strpos(domain, $2) > 0
			order by domain limit $3`, name, q, limit)
	}
	if err != nil {
		return nil, nil, err
	}
	domains, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, nil, err
	}
	if domains == nil {
		domains = []string{}
	}
	return c, domains, nil
}

// ErrListCategory refuses to edit an imported category by hand.
var ErrListCategory = errors.New("imported categories cannot be edited")

// PutCustomWebCategory creates or replaces a custom category and its domains
// (normalized, without duplicates). An imported category of that name is
// ErrListCategory.
func (s *Store) PutCustomWebCategory(ctx context.Context, c *WebCategory, domains []string) (*WebCategory, error) {
	err := s.tx(ctx, func(tx pgx.Tx) error {
		var source string
		err := tx.QueryRow(ctx, `select source from web_categories where name=$1 for update`, c.Name).Scan(&source)
		switch {
		case errors.Is(err, pgx.ErrNoRows):
		case err != nil:
			return err
		case source != CategoryCustom:
			return ErrListCategory
		}
		if _, err := tx.Exec(ctx, `insert into web_categories (name, label, description, source, domain_count, updated_at)
			values ($1,$2,$3,'custom',$4,now()) on conflict (name) do update set label=excluded.label,
			description=excluded.description, domain_count=excluded.domain_count, updated_at=now()`,
			c.Name, c.Label, c.Description, len(domains)); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `delete from web_category_domains where category=$1`, c.Name); err != nil {
			return err
		}
		_, err = tx.CopyFrom(ctx, pgx.Identifier{"web_category_domains"}, []string{"domain", "category"},
			pgx.CopyFromSlice(len(domains), func(i int) ([]any, error) { return []any{domains[i], c.Name}, nil }))
		return err
	})
	if err != nil {
		return nil, mapErr(err)
	}
	out, _, err := s.GetWebCategory(ctx, c.Name, "", 1)
	return out, err
}

func (s *Store) DeleteWebCategory(ctx context.Context, name string) error {
	ct, err := s.pool.Exec(ctx, `delete from web_categories where name=$1`, name)
	if err != nil {
		return mapErr(err)
	}
	if ct.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// CategoriesOf returns, for each of domains listed in at least one category,
// its categories (sorted). Domains match exactly: callers pass a host and
// its parent domains.
func (s *Store) CategoriesOf(ctx context.Context, domains []string) (map[string][]string, error) {
	out := map[string][]string{}
	if len(domains) == 0 {
		return out, nil
	}
	rows, err := s.pool.Query(ctx, `select domain, category from web_category_domains where domain = any($1)
		order by domain, category`, domains)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var d, c string
		if err := rows.Scan(&d, &c); err != nil {
			return nil, err
		}
		out[d] = append(out[d], c)
	}
	return out, rows.Err()
}

// CategoryRow is one domain of an imported category.
type CategoryRow struct{ Domain, Category string }

// CategoryInfo labels an imported category.
type CategoryInfo struct{ Label, Description string }

// ImportResult sums up ReplaceListCategories.
type ImportResult struct {
	Categories int
	Domains    int64
	// Skipped are categories of the archive whose name a custom category
	// already uses; the custom category is kept.
	Skipped []string
}

// ReplaceListCategories replaces imported categories with the rows next
// yields (next returns ok=false at the end), in one transaction. With only
// empty every imported category is replaced, and those absent from the rows
// are deleted; otherwise only the categories named in only are. Custom
// categories are never touched: an imported category with the name of a
// custom one is skipped. Rows may repeat. info labels categories.
func (s *Store) ReplaceListCategories(ctx context.Context, only []string, info map[string]CategoryInfo,
	next func() (CategoryRow, bool, error)) (*ImportResult, error) {
	res := &ImportResult{}
	err := s.tx(ctx, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `set local work_mem = '256MB'`); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `create temp table import_domains (domain text not null, category text not null)
			on commit drop`); err != nil {
			return err
		}
		if _, err := tx.CopyFrom(ctx, pgx.Identifier{"import_domains"}, []string{"domain", "category"},
			pgx.CopyFromFunc(func() ([]any, error) {
				r, ok, err := next()
				if err != nil || !ok {
					return nil, err
				}
				return []any{r.Domain, r.Category}, nil
			})); err != nil {
			return fmt.Errorf("copy: %w", err)
		}
		if len(only) > 0 {
			if _, err := tx.Exec(ctx, `delete from import_domains where not (category = any($1))`, only); err != nil {
				return err
			}
		}
		// Custom categories win over imported ones of the same name.
		rows, err := tx.Query(ctx, `select distinct i.category from import_domains i
			join web_categories c on c.name = i.category and c.source = 'custom' order by 1`)
		if err != nil {
			return err
		}
		if res.Skipped, err = pgx.CollectRows(rows, pgx.RowTo[string]); err != nil {
			return err
		}
		if len(res.Skipped) > 0 {
			if _, err := tx.Exec(ctx, `delete from import_domains where category = any($1)`, res.Skipped); err != nil {
				return err
			}
		}
		// Drop the imported categories being replaced (domains go first:
		// a plain delete is cheaper than the cascade for millions of rows).
		scope := `select name from web_categories where source = 'list'`
		args := []any{}
		if len(only) > 0 {
			scope += ` and name = any($1)`
			args = append(args, only)
		}
		if _, err := tx.Exec(ctx, `delete from web_category_domains where category in (`+scope+`)`, args...); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `delete from web_categories where name in (`+scope+`)`, args...); err != nil {
			return err
		}
		var names, labels, descs []string
		for n, i := range info {
			names, labels, descs = append(names, n), append(labels, i.Label), append(descs, i.Description)
		}
		ct, err := tx.Exec(ctx, `insert into web_categories (name, label, description, source, domain_count, updated_at)
			select i.category, coalesce(l.label, ''), coalesce(l.description, ''), 'list', count(distinct i.domain), now()
			from import_domains i
			left join unnest($1::text[], $2::text[], $3::text[]) as l(name, label, description) on l.name = i.category
			group by i.category, l.label, l.description`, names, labels, descs)
		if err != nil {
			return err
		}
		res.Categories = int(ct.RowsAffected())
		// No row of these categories is left, so only duplicates within the
		// import can collide: distinct, not "on conflict" (twice as slow).
		// Sorted, the primary key index fills in order.
		ct, err = tx.Exec(ctx, `insert into web_category_domains (domain, category)
			select distinct domain, category from import_domains order by domain, category`)
		if err != nil {
			return err
		}
		res.Domains = ct.RowsAffected()
		return nil
	})
	if err != nil {
		return nil, mapErr(err)
	}
	return res, nil
}
