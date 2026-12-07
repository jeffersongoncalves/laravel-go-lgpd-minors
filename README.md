![Laravel Go LGPD Minors](banners/laravel-go-lgpd-minors.png)

# Laravel Go LGPD Minors

[![Release](https://img.shields.io/github/v/release/jeffersongoncalves/laravel-go-lgpd-minors?style=flat-square)](https://github.com/jeffersongoncalves/laravel-go-lgpd-minors/releases)
[![Tests](https://img.shields.io/github/actions/workflow/status/jeffersongoncalves/laravel-go-lgpd-minors/tests.yml?branch=main&label=tests&style=flat-square)](https://github.com/jeffersongoncalves/laravel-go-lgpd-minors/actions/workflows/tests.yml)
[![License](https://img.shields.io/github/license/jeffersongoncalves/laravel-go-lgpd-minors?style=flat-square)](LICENSE.md)

Children and adolescents online (ECA Digital, Lei 15.211/2025, Decreto 12.880/2026) for [Laravel for Go](https://go.laravel.com): keep an age band instead of the birth date, from age assurance results that expire; treat users with no result as minors when the product is likely accessed by them; link accounts of children and young adolescents to a guardian; allow profiling only for reliably verified adults; suspend accounts with an appeal; and guard routes with `EnsureVerifiedAdult` and `BlockSuspended`.

Go port of [jeffersongoncalves/laravel-lgpd-minors](https://github.com/jeffersongoncalves/laravel-lgpd-minors).

> Laravel for Go is in beta (0.x). This module follows it and may break with it until 1.0.

## Installation

```bash
go get github.com/jeffersongoncalves/laravel-go-lgpd-minors
```

```go
import "github.com/jeffersongoncalves/laravel-go-lgpd-minors"

laravel.Options{
	Packages: []laravel.Package{lgpdminors.New()}, // 3 tables + lgpd:minors
}

route.Get("/adult-content", show).Middleware(lgpdminors.EnsureVerifiedAdult{})
route.Middleware(lgpdminors.BlockSuspended{}).Group(...)
```

| Env | Default | |
|---|---|---|
| `LGPD_MINORS_LIKELY_ACCESS` | `true` | Product likely accessed by minors (art. 1): unknown ages count as minors |
| `LGPD_MINORS_VERIFY_URL` | | Where `EnsureVerifiedAdult` sends the others (empty: 403) |

Reliable methods (OS and store signals, document, facial estimation, verifiable credential; never self-declaration) and how long each result is valid (30 days for signals, a year for the rest) are in `lgpdminors.Config`. The middlewares find the user with `auth.ID` as a `privacy.Subject` of kind `UserKind` (`User`).

## Usage

```go
minors := lgpdminors.From(r)
ana := privacy.NewSubject("User", user.ID)

minors.Assure(r, ana, lgpdminors.BandFromAge(14), lgpdminors.Document, "idwall")
minors.Band(r, &ana)               // young_adolescent (reliable results win, most protective band)
minors.TreatAsMinor(r, &ana)
minors.AllowsProfiling(r, &ana)    // only reliably verified adults (art. 22)
minors.NeedsGuardian(r, ana)       // under 17 without a verified guardian (art. 24)

link, _ := lgpdminors.Link(r, ana, mom, "mother", false)
lgpdminors.VerifyLink(r, &link)
lgpdminors.Guardians(r, ana)

s, _ := lgpdminors.Suspend(r, ana, "No guardian")
lgpdminors.FileAppeal(r, &s, "My mother is linked now")
lgpdminors.Lift(r, &s, "Guardian verified") // or Uphold
```

```bash
your-app lgpd:minors [--json]   # minors missing a guardian, appeals awaiting a decision
```

Errors come back as `error` (appealing a decided suspension, query errors). Differences from the PHP package: no Blade views or notifications; subjects are `privacy.Subject` values, not models.

## Testing

```bash
go test ./...
```

## License

The MIT License (MIT). See [LICENSE](LICENSE.md).
