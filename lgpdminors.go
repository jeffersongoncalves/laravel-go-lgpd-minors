// Package lgpdminors is children and adolescents online (ECA Digital, Lei 15.211/2025, Decreto
// 12.880/2026) for Laravel for Go: keep an age band instead of the birth date, from age
// assurance results that expire; treat users with no result as minors when the product is likely
// accessed by them; link accounts of children and young adolescents to a guardian; allow
// profiling only for reliably verified adults; suspend accounts with an appeal; and guard routes
// with EnsureVerifiedAdult and BlockSuspended.
package lgpdminors

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"net/http"
	"slices"
	"time"

	laravel "go.laravel.com"
	"go.laravel.com/auth"
	"go.laravel.com/console"
	"go.laravel.com/date"
	"go.laravel.com/db"
	"go.laravel.com/model"
	"go.laravel.com/schema"
	"go.laravel.com/web"

	"github.com/jeffersongoncalves/laravel-go-privacy"
)

// AgeBand is the age range kept instead of the birth date (Decreto 12.880/2026, art. 25, § 1).
type AgeBand string

const (
	// Child is under 12 (ECA, art. 2).
	Child AgeBand = "child"
	// YoungAdolescent is 12 to 16: linked to a guardian (Lei 15.211/2025, art. 24).
	YoungAdolescent AgeBand = "young_adolescent"
	// Adolescent is 17.
	Adolescent AgeBand = "adolescent"
	Adult      AgeBand = "adult"
	Unknown    AgeBand = "unknown"
)

// BandFromAge returns the band of an age in years.
func BandFromAge(age int) AgeBand {
	switch {
	case age < 12:
		return Child
	case age <= 16:
		return YoungAdolescent
	case age == 17:
		return Adolescent
	}
	return Adult
}

func (b AgeBand) IsMinor() bool { return b == Child || b == YoungAdolescent || b == Adolescent }

// NeedsGuardian reads "até 16 anos" inclusively (the more protective reading).
func (b AgeBand) NeedsGuardian() bool { return b == Child || b == YoungAdolescent }

// Protection is higher for a more protective band: it picks the band when results diverge
// (art. 25, § 4).
func (b AgeBand) Protection() int {
	return map[AgeBand]int{Child: 4, YoungAdolescent: 3, Adolescent: 2, Adult: 1}[b]
}

// AssuranceMethod is how an age was assured.
type AssuranceMethod string

const (
	// SelfDeclaration is never enough for adult-only content (Lei 15.211/2025, art. 9, § 1).
	SelfDeclaration AssuranceMethod = "self_declaration"
	// OSSignal is the operating system's age signal (Decreto 12.880/2026, art. 26).
	OSSignal AssuranceMethod = "os_signal"
	// StoreSignal is the app store's age signal (Decreto 12.880/2026, art. 26).
	StoreSignal          AssuranceMethod = "store_signal"
	Document             AssuranceMethod = "document"
	FacialEstimation     AssuranceMethod = "facial_estimation"
	VerifiableCredential AssuranceMethod = "verifiable_credential"
	// Guardian is the age stated by a linked, verified guardian.
	Guardian AssuranceMethod = "guardian"
)

// Config is the package config.
type Config struct {
	// ReliableMethods count as reliable verification (art. 9, § 1). Never self-declaration.
	ReliableMethods []AssuranceMethod
	// ValidFor is how long a result stays valid, per method (missing or zero = forever). Expired
	// results are ignored, so users are asked again as they grow up.
	ValidFor map[AssuranceMethod]privacy.Period
	// LikelyAccess (LGPD_MINORS_LIKELY_ACCESS, default true): the product is likely accessed by
	// minors (art. 1), so users with no age result are treated as minors where it matters.
	LikelyAccess bool
	// VerifyURL (LGPD_MINORS_VERIFY_URL) is where EnsureVerifiedAdult sends users; empty = 403.
	VerifyURL string
	// UserKind is the privacy.Subject kind of the logged-in user (auth.ID) in the middleware;
	// default User.
	UserKind string
}

// DefaultConfig is the Decree's defaults.
func DefaultConfig() Config {
	return Config{
		ReliableMethods: []AssuranceMethod{OSSignal, StoreSignal, Document, FacialEstimation, VerifiableCredential},
		ValidFor: map[AssuranceMethod]privacy.Period{
			SelfDeclaration: privacy.Years(1), OSSignal: privacy.Days(30), StoreSignal: privacy.Days(30),
			Document: privacy.Years(1), FacialEstimation: privacy.Years(1), VerifiableCredential: privacy.Years(1),
			Guardian: privacy.Years(1),
		},
		LikelyAccess: true,
		UserKind:     "User",
	}
}

// Package registers the migration and lgpd:minors.
type Package struct {
	configure []func(cfg *Config)
	config    Config
}

// New returns the package. configure runs after the env vars.
func New(configure ...func(cfg *Config)) *Package {
	p := &Package{configure: configure, config: DefaultConfig()}
	for _, c := range configure {
		c(&p.config)
	}
	return p
}

// Register reads LGPD_MINORS_*, adds the migration, the command and the service.
func (p *Package) Register(app *laravel.Registrar) error {
	cfg := DefaultConfig()
	cfg.LikelyAccess = app.Env().Bool("LGPD_MINORS_LIKELY_ACCESS", true)
	cfg.VerifyURL = app.Env().String("LGPD_MINORS_VERIFY_URL", "")
	for _, c := range p.configure {
		c(&cfg)
	}
	p.config = cfg
	app.Services(p)
	app.Migrations(Migrations...)
	app.Commands(&MinorsCommand{})
	return nil
}

// From resolves the registered service.
func From(ctx context.Context) *Package { return laravel.ServicesOf[*Package](ctx) }

func now(ctx context.Context) time.Time { return date.Now(ctx).UTC() }

// AgeAssurance is an age assurance result.
type AgeAssurance struct {
	ID          int64
	SubjectType string
	SubjectID   string
	Band        AgeBand
	Method      AssuranceMethod
	Provider    *string
	AssuredAt   time.Time
	ExpiresAt   *time.Time
	CreatedAt   time.Time
	UpdatedAt   time.Time
}

func (AgeAssurance) TableName() string { return "lgpd_age_assurances" }

func (a AgeAssurance) valid(at time.Time) bool { return a.ExpiresAt == nil || a.ExpiresAt.After(at) }

// GuardianLink links a minor to a guardian. Only a verified, unrevoked link counts.
type GuardianLink struct {
	ID           int64
	MinorType    string
	MinorID      string
	GuardianType string
	GuardianID   string
	Relationship *string
	VerifiedAt   *time.Time
	RevokedAt    *time.Time
	CreatedAt    time.Time
	UpdatedAt    time.Time
}

func (GuardianLink) TableName() string { return "lgpd_guardian_links" }

func (l GuardianLink) IsActive() bool { return l.VerifiedAt != nil && l.RevokedAt == nil }

// VerifyLink marks the link as verified.
func VerifyLink(ctx context.Context, l *GuardianLink) error {
	return model.Update(ctx, l, db.Values{"verified_at": now(ctx)})
}

// RevokeLink revokes the link.
func RevokeLink(ctx context.Context, l *GuardianLink) error {
	return model.Update(ctx, l, db.Values{"revoked_at": now(ctx)})
}

// Suspension outcomes.
const (
	Lifted = "lifted"
	Upheld = "upheld"
)

// Suspension is a suspended account, with its appeal.
type Suspension struct {
	ID          int64
	SubjectType string
	SubjectID   string
	Reason      string
	Appeal      *string
	AppealedAt  *time.Time
	// Outcome is Lifted, Upheld, or nil while undecided.
	Outcome    *string
	Decision   *string
	ResolvedAt *time.Time
	CreatedAt  time.Time
	UpdatedAt  time.Time
}

func (Suspension) TableName() string { return "lgpd_minor_suspensions" }

func (s Suspension) IsInForce() bool      { return s.Outcome == nil || *s.Outcome != Lifted }
func (s Suspension) AwaitsDecision() bool { return s.AppealedAt != nil && s.ResolvedAt == nil }

// ErrDecided is returned when appealing a suspension already decided.
var ErrDecided = errors.New("lgpdminors: this suspension was already decided")

// FileAppeal records the subject's appeal.
func FileAppeal(ctx context.Context, s *Suspension, text string) error {
	if s.ResolvedAt != nil {
		return ErrDecided
	}
	return model.Update(ctx, s, db.Values{"appeal": text, "appealed_at": now(ctx)})
}

// Lift ends the suspension.
func Lift(ctx context.Context, s *Suspension, decision string) error {
	return resolve(ctx, s, Lifted, decision)
}

// Uphold keeps the suspension.
func Uphold(ctx context.Context, s *Suspension, decision string) error {
	return resolve(ctx, s, Upheld, decision)
}

func resolve(ctx context.Context, s *Suspension, outcome, decision string) error {
	var d *string
	if decision != "" {
		d = &decision
	}
	return model.Update(ctx, s, db.Values{"outcome": outcome, "decision": d, "resolved_at": now(ctx)})
}

// Assure records an age assurance result; provider may be empty.
func (p *Package) Assure(ctx context.Context, subject privacy.Subject, band AgeBand, method AssuranceMethod, provider string) (AgeAssurance, error) {
	at := now(ctx)
	a := AgeAssurance{SubjectType: subject.Kind, SubjectID: subject.ID, Band: band, Method: method, AssuredAt: at}
	if provider != "" {
		a.Provider = &provider
	}
	if period := p.config.ValidFor[method]; !period.IsZero() {
		expires := at.AddDate(period.Years, period.Months, period.Days)
		a.ExpiresAt = &expires
	}
	err := model.Create(ctx, &a)
	return a, err
}

// decide returns the subject's band and whether it comes from a reliable method. Reliable
// results win over self-declared ones; among them, the most protective band.
func (p *Package) decide(ctx context.Context, subject *privacy.Subject) (AgeBand, bool, error) {
	if subject == nil {
		return Unknown, false, nil
	}
	all, err := model.Query[AgeAssurance]().WhereEq("subject_type", subject.Kind).WhereEq("subject_id", subject.ID).Get(ctx)
	if err != nil {
		return Unknown, false, err
	}
	at := now(ctx)
	var valid, reliable []AgeAssurance
	for _, a := range all {
		if !a.valid(at) {
			continue
		}
		valid = append(valid, a)
		if slices.Contains(p.config.ReliableMethods, a.Method) {
			reliable = append(reliable, a)
		}
	}
	counted := valid
	if reliable != nil {
		counted = reliable
	}
	band := Unknown
	for _, a := range counted {
		if a.Band.Protection() > band.Protection() {
			band = a.Band
		}
	}
	return band, reliable != nil, nil
}

// Band is the subject's age band (Unknown for nil or no valid result).
func (p *Package) Band(ctx context.Context, subject *privacy.Subject) (AgeBand, error) {
	band, _, err := p.decide(ctx, subject)
	return band, err
}

// IsVerifiedAdult reports that a reliable method says adult.
func (p *Package) IsVerifiedAdult(ctx context.Context, subject *privacy.Subject) (bool, error) {
	band, reliable, err := p.decide(ctx, subject)
	return reliable && band == Adult, err
}

// TreatAsMinor reports a minor, or an unknown age when the product is likely accessed by minors.
func (p *Package) TreatAsMinor(ctx context.Context, subject *privacy.Subject) (bool, error) {
	band, err := p.Band(ctx, subject)
	return band.IsMinor() || (band == Unknown && p.config.LikelyAccess), err
}

// AllowsProfiling allows profiling and targeted ads only for reliably verified adults (art. 22).
func (p *Package) AllowsProfiling(ctx context.Context, subject *privacy.Subject) (bool, error) {
	return p.IsVerifiedAdult(ctx, subject)
}

// NeedsGuardian reports a child or young adolescent without an active guardian link.
func (p *Package) NeedsGuardian(ctx context.Context, subject privacy.Subject) (bool, error) {
	band, err := p.Band(ctx, &subject)
	if err != nil || !band.NeedsGuardian() {
		return false, err
	}
	has, err := HasGuardian(ctx, subject)
	return !has, err
}

// CanLowerProtection reports whether the subject may turn off the protective defaults: not
// treated as a minor, or with a guardian.
func (p *Package) CanLowerProtection(ctx context.Context, subject *privacy.Subject) (bool, error) {
	if subject == nil {
		return false, nil
	}
	minor, err := p.TreatAsMinor(ctx, subject)
	if err != nil || !minor {
		return !minor, err
	}
	return HasGuardian(ctx, *subject)
}

func activeLinks(minor privacy.Subject) *model.Builder[GuardianLink] {
	return model.Query[GuardianLink]().WhereEq("minor_type", minor.Kind).WhereEq("minor_id", minor.ID).
		WhereNotNull("verified_at").WhereNull("revoked_at")
}

// HasGuardian reports an active guardian link.
func HasGuardian(ctx context.Context, minor privacy.Subject) (bool, error) {
	return activeLinks(minor).Exists(ctx)
}

// Link links a minor to a guardian. Only a verified link counts (or call VerifyLink later).
func Link(ctx context.Context, minor, guardian privacy.Subject, relationship string, verified bool) (GuardianLink, error) {
	l := GuardianLink{MinorType: minor.Kind, MinorID: minor.ID, GuardianType: guardian.Kind, GuardianID: guardian.ID}
	if relationship != "" {
		l.Relationship = &relationship
	}
	if verified {
		at := now(ctx)
		l.VerifiedAt = &at
	}
	err := model.Create(ctx, &l)
	return l, err
}

// Guardians returns the minor's active guardians.
func Guardians(ctx context.Context, minor privacy.Subject) ([]privacy.Subject, error) {
	links, err := activeLinks(minor).Get(ctx)
	guardians := make([]privacy.Subject, len(links))
	for i, l := range links {
		guardians[i] = privacy.Subject{Kind: l.GuardianType, ID: l.GuardianID}
	}
	return guardians, err
}

// Suspend suspends an account (art. 24: accounts of minors under 16 not linked to a guardian...).
func Suspend(ctx context.Context, subject privacy.Subject, reason string) (Suspension, error) {
	s := Suspension{SubjectType: subject.Kind, SubjectID: subject.ID, Reason: reason}
	err := model.Create(ctx, &s)
	return s, err
}

// SuspensionOf returns the latest suspension in force, or nil.
func SuspensionOf(ctx context.Context, subject *privacy.Subject) (*Suspension, error) {
	if subject == nil {
		return nil, nil
	}
	s, err := model.Query[Suspension]().WhereEq("subject_type", subject.Kind).WhereEq("subject_id", subject.ID).
		WhereGroup(func(q *model.Builder[Suspension]) *model.Builder[Suspension] {
			return q.WhereNull("outcome").OrWhere("outcome", "<>", Lifted)
		}).OrderByDesc("id").First(ctx)
	if db.IsNotFound(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &s, nil
}

// IsSuspended reports a suspension in force.
func IsSuspended(ctx context.Context, subject *privacy.Subject) (bool, error) {
	s, err := SuspensionOf(ctx, subject)
	return s != nil, err
}

// MissingGuardian lists the subjects with a valid age result who need a guardian and have none.
func (p *Package) MissingGuardian(ctx context.Context) ([]privacy.Subject, error) {
	all, err := model.Query[AgeAssurance]().OrderBy("id").Get(ctx)
	if err != nil {
		return nil, err
	}
	at := now(ctx)
	var subjects []privacy.Subject
	for _, a := range all {
		s := privacy.Subject{Kind: a.SubjectType, ID: a.SubjectID}
		if a.valid(at) && !slices.Contains(subjects, s) {
			subjects = append(subjects, s)
		}
	}
	missing := []privacy.Subject{}
	for _, s := range subjects {
		needs, err := p.NeedsGuardian(ctx, s)
		if err != nil {
			return nil, err
		}
		if needs {
			missing = append(missing, s)
		}
	}
	return missing, nil
}

// AwaitingDecision returns the appealed suspensions not decided yet, oldest appeal first.
func AwaitingDecision(ctx context.Context) ([]Suspension, error) {
	return model.Query[Suspension]().WhereNotNull("appealed_at").WhereNull("resolved_at").OrderBy("appealed_at").Get(ctx)
}

func (p *Package) user(r *web.Request) *privacy.Subject {
	id := auth.ID(r)
	if id == "" {
		return nil
	}
	return &privacy.Subject{Kind: p.config.UserKind, ID: id}
}

// EnsureVerifiedAdult lets only reliably verified adults through: the others go to
// LGPD_MINORS_VERIFY_URL, or get a 403.
type EnsureVerifiedAdult struct{}

func (EnsureVerifiedAdult) Handle(r *web.Request, next web.Next) *web.Response {
	p := From(r)
	adult, err := p.IsVerifiedAdult(r, p.user(r))
	if err != nil {
		return web.Fail(err)
	}
	if adult {
		return next(r)
	}
	if p.config.VerifyURL != "" && !r.WantsJSON() {
		return web.Redirect(p.config.VerifyURL)
	}
	return web.Abortf(http.StatusForbidden, "Age verification required.")
}

// BlockSuspended blocks suspended accounts with a 403.
type BlockSuspended struct{}

func (BlockSuspended) Handle(r *web.Request, next web.Next) *web.Response {
	suspended, err := IsSuspended(r, From(r).user(r))
	if err != nil {
		return web.Fail(err)
	}
	if suspended {
		return web.Abortf(http.StatusForbidden, "This account is suspended. You can appeal the decision.")
	}
	return next(r)
}

// MinorsCommand is lgpd:minors [--json]: minors missing a guardian and appeals awaiting a decision.
type MinorsCommand struct{ json bool }

func (*MinorsCommand) Name() string { return "lgpd:minors" }
func (*MinorsCommand) Description() string {
	return "List minors missing a guardian and suspension appeals awaiting a decision"
}
func (c *MinorsCommand) Flags(flags *flag.FlagSet) {
	flags.BoolVar(&c.json, "json", false, "Print JSON")
}
func (c *MinorsCommand) Run(ctx context.Context, out *console.Console) error {
	missing, err := From(ctx).MissingGuardian(ctx)
	if err != nil {
		return err
	}
	appeals, err := AwaitingDecision(ctx)
	if err != nil {
		return err
	}
	if c.json {
		b, err := json.MarshalIndent(map[string]any{"missing_guardian": missing, "appeals": appeals}, "", "  ")
		if err != nil {
			return err
		}
		out.Line(string(b))
		return nil
	}
	out.Linef("%d minor(s) without a linked guardian.", len(missing))
	for _, s := range missing {
		out.Linef("  %s#%s", s.Kind, s.ID)
	}
	out.Linef("%d appeal(s) awaiting a decision.", len(appeals))
	for _, s := range appeals {
		out.Linef("  #%d %s#%s", s.ID, s.SubjectType, s.SubjectID)
	}
	return nil
}

// Migrations creates lgpd_age_assurances, lgpd_guardian_links and lgpd_minor_suspensions.
var Migrations = []db.Migration{{Name: "2026_12_07_400000_create_lgpd_minors_tables", Run: func(ctx context.Context) error {
	return errors.Join(
		schema.Create(ctx, "lgpd_age_assurances", func(t *schema.Blueprint) {
			t.ID()
			t.String("subject_type")
			t.String("subject_id")
			t.String("band").Length(20)
			t.String("method").Length(30)
			t.String("provider").Nullable()
			t.Timestamp("assured_at")
			t.Timestamp("expires_at").Nullable()
			t.Timestamps()
			t.Index("subject_type", "subject_id")
		}),
		schema.Create(ctx, "lgpd_guardian_links", func(t *schema.Blueprint) {
			t.ID()
			t.String("minor_type")
			t.String("minor_id")
			t.String("guardian_type")
			t.String("guardian_id")
			t.String("relationship").Nullable()
			t.Timestamp("verified_at").Nullable()
			t.Timestamp("revoked_at").Nullable()
			t.Timestamps()
			t.Index("minor_type", "minor_id")
			t.Index("guardian_type", "guardian_id")
		}),
		schema.Create(ctx, "lgpd_minor_suspensions", func(t *schema.Blueprint) {
			t.ID()
			t.String("subject_type")
			t.String("subject_id")
			t.Text("reason")
			t.Text("appeal").Nullable()
			t.Timestamp("appealed_at").Nullable()
			t.String("outcome").Length(10).Nullable()
			t.Text("decision").Nullable()
			t.Timestamp("resolved_at").Nullable()
			t.Timestamps()
			t.Index("subject_type", "subject_id")
		}),
	)
}}}
