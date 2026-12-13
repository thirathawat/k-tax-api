# Contributing to K-Tax API

Use fictional filings in issues, tests and pull requests. Keep real taxpayer
data, credentials, tokens and database URLs out of examples and attachments.
[Report security concerns privately][report].

[report]: https://github.com/thirathawat/k-tax-api/security/advisories/new

## Prepare a change

Follow the [README](README.md) to run the API locally. For a bug fix, add a
test that reproduces the problem before you change the code.

*   For tax changes, add tests in `internal/tax` for values below, at and
    above the affected bracket boundary, deduction cap or rounding threshold.
*   For HTTP changes, test the status code and response body in `internal/api`.
    Update the [OpenAPI description](docs/openapi.yaml) and any affected
    README examples.

## Check your work

Format changed Go files with `gofmt` and run the checks in the README.
For changes to deduction storage, run the PostgreSQL tests against a
disposable local database. In the pull request, describe the behavior change
and list the checks you ran.
