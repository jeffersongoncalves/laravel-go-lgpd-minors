package lgpdminors_test

import (
	"slices"
	"testing"

	laravel "go.laravel.com"
	"go.laravel.com/config"
	"go.laravel.com/db"
	"go.laravel.com/db/sqlite"
	"go.laravel.com/laraveltest"
	"go.laravel.com/routing"
	"go.laravel.com/web"

	"github.com/jeffersongoncalves/laravel-go-lgpd-minors"
	"github.com/jeffersongoncalves/laravel-go-privacy"
)

func must[T any](v T, err error) T {
	if err != nil {
		panic(err)
	}
	return v
}

func ok(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func TestBandsFromAge(t *testing.T) {
	for age, want := range map[int]lgpdminors.AgeBand{11: lgpdminors.Child, 16: lgpdminors.YoungAdolescent,
		17: lgpdminors.Adolescent, 18: lgpdminors.Adult} {
		if got := lgpdminors.BandFromAge(age); got != want {
			t.Errorf("%d = %s", age, got)
		}
	}
}

func TestAgeAssuranceGuardiansAndSuspensions(t *testing.T) {
	client := laraveltest.New(t, laravel.Options{
		Drivers:  []db.Driver{sqlite.Driver},
		Packages: []laravel.Package{lgpdminors.New()},
		Routes: laravel.Routes{Web: func(route *routing.Router, _ *config.Config) {
			hello := func(*web.Request) *web.Response { return web.Text("hello") }
			route.Get("/adults", hello).Middleware(lgpdminors.EnsureVerifiedAdult{})
			route.Get("/feed", hello).Middleware(lgpdminors.BlockSuspended{})
		}},
	}, laraveltest.Env(map[string]string{"DATABASE_URL": "sqlite::memory:"}), laraveltest.RefreshDatabase)
	ctx := client.Context()
	minors := lgpdminors.From(ctx)
	ana, mom := privacy.NewSubject("User", 1), privacy.NewSubject("User", 2)

	if must(minors.Band(ctx, &ana)) != lgpdminors.Unknown || !must(minors.TreatAsMinor(ctx, &ana)) {
		t.Error("unknown, likely access")
	}
	if must(minors.CanLowerProtection(ctx, nil)) {
		t.Error("guest")
	}

	must(minors.Assure(ctx, ana, lgpdminors.Adult, lgpdminors.SelfDeclaration, ""))
	if must(minors.IsVerifiedAdult(ctx, &ana)) || must(minors.AllowsProfiling(ctx, &ana)) {
		t.Error("self-declaration isn't reliable")
	}
	must(minors.Assure(ctx, ana, lgpdminors.BandFromAge(14), lgpdminors.Document, "idwall"))
	if must(minors.Band(ctx, &ana)) != lgpdminors.YoungAdolescent {
		t.Error("reliable result wins")
	}
	if !must(minors.NeedsGuardian(ctx, ana)) || !slices.Equal(must(minors.MissingGuardian(ctx)), []privacy.Subject{ana}) {
		t.Error("needs a guardian")
	}
	client.Command("lgpd:minors").AssertSuccessful().AssertOutputContains("1 minor(s) without a linked guardian.")

	pending := must(lgpdminors.Link(ctx, ana, mom, "mother", false))
	if !must(minors.NeedsGuardian(ctx, ana)) {
		t.Error("unverified link")
	}
	ok(t, lgpdminors.VerifyLink(ctx, &pending))
	if must(minors.NeedsGuardian(ctx, ana)) || !slices.Equal(must(lgpdminors.Guardians(ctx, ana)), []privacy.Subject{mom}) ||
		!must(minors.CanLowerProtection(ctx, &ana)) || len(must(minors.MissingGuardian(ctx))) != 0 {
		t.Error("verified guardian")
	}

	suspension := must(lgpdminors.Suspend(ctx, ana, "No guardian"))
	if !must(lgpdminors.IsSuspended(ctx, &ana)) {
		t.Error("suspended")
	}
	ok(t, lgpdminors.FileAppeal(ctx, &suspension, "My mother is linked now"))
	if len(must(lgpdminors.AwaitingDecision(ctx))) != 1 {
		t.Error("awaiting decision")
	}
	ok(t, lgpdminors.Lift(ctx, &suspension, "Guardian verified"))
	if must(lgpdminors.IsSuspended(ctx, &ana)) || lgpdminors.FileAppeal(ctx, &suspension, "again") == nil {
		t.Error("lifted, decided")
	}

	client.Get("/adults").AssertStatus(403)
	client.Get("/feed").AssertOK().AssertSee("hello")
}
