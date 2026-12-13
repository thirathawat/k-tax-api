# K-Tax API

[![Verify K-Tax](https://github.com/thirathawat/k-tax-api/actions/workflows/ci.yml/badge.svg?branch=main)](https://github.com/thirathawat/k-tax-api/actions/workflows/ci.yml)

K-Tax calculates personal income tax for tax year 2567 (2024) using the
fixed rates below. Submit one filing as JSON or a batch as CSV. PostgreSQL
stores only the two deduction settings. The service does not save filings.

[OpenAPI contract](docs/openapi.yaml) | [Local setup](#run-locally) |
[Tests](#run-checks) | [Contributing](CONTRIBUTING.md) |
[Security](SECURITY.md)

Gin routes requests to the HTTP handlers in [internal/api](internal/api).
[internal/tax](internal/tax) owns validation and arithmetic.
[internal/postgres](internal/postgres) uses pgx to read and update settings.

## Run locally

Use Go 1.26.12 or later, Docker Compose and curl. Clone the repository
and run the commands from its root.

```sh
git clone https://github.com/thirathawat/k-tax-api.git
cd k-tax-api
```

The Compose credentials are for local development only.

1.  Start PostgreSQL in one terminal. Wait for it to accept connections.

    ```sh
    docker compose up
    ```

2.  In another Bash or Zsh terminal, set the variables and start the API.
    Enter a nonempty local password when prompted. The process creates
    the table and initial settings on first use.

    ```bash
    export PORT=8080
    export DATABASE_URL='postgres://postgres:postgres@127.0.0.1:5432/ktaxes?sslmode=disable'
    export ADMIN_USERNAME='adminTax'
    printf 'Choose a local admin password (input hidden) '
    IFS= read -r -s ADMIN_PASSWORD
    printf '\n'
    export ADMIN_PASSWORD
    go run main.go
    ```

3.  Check readiness from a third terminal. A healthy service returns HTTP 200.

    ```sh
    curl -i http://127.0.0.1:8080/readyz
    ```

Press Ctrl+C in the API terminal to stop the server. The Compose volume
retains changes to deductions across restarts.

## Calculate one filing

`POST /tax/calculations` requires `totalIncome`, `wht` (tax withheld) and
`allowances`. Use `[]` if you have no additional deductions. Each allowance
must include an `allowanceType` of `donation` or `k-receipt` and an `amount`.

```sh
curl -sS http://127.0.0.1:8080/tax/calculations \
  -H 'Content-Type: application/json' \
  -d '{
    "totalIncome": 500000,
    "wht": 15000,
    "allowances": [
      {"allowanceType": "donation", "amount": 100000},
      {"allowanceType": "k-receipt", "amount": 200000}
    ]
  }'
```

With the initial settings, taxable income is 290,000 baht. The five
`taxLevel` entries show tax before withholding. The 14,000 baht charge
and 15,000 baht withheld leave a 1,000 baht refund. When a refund is due, the
API returns zero in `tax` and the refund in `taxRefund`. Otherwise, it returns
the balance due in `tax` and omits `taxRefund`. The final bracket label uses
Thai text for "and above", shown here as JSON Unicode escapes.

```json
{
  "tax": 0.00,
  "taxLevel": [
    {"level": "0-150,000", "tax": 0.00},
    {"level": "150,001-500,000", "tax": 14000.00},
    {"level": "500,001-1,000,000", "tax": 0.00},
    {"level": "1,000,001-2,000,000", "tax": 0.00},
    {"level": "2,000,001 \u0e02\u0e36\u0e49\u0e19\u0e44\u0e1b", "tax": 0.00}
  ],
  "taxRefund": 1000.00
}
```

### Amounts and rates

Use nonnegative decimal numbers in baht with at most two fractional digits.
The maximum is 92,233,720,368,547,758.07 baht. Send plain numbers without
quotes, thousands separators or exponent notation. Withholding cannot
exceed total income.

Every monetary response field is a JSON number in baht with two decimal
places. Clients that need exact satang at the upper end of the range should
use a decimal-aware decoder. In Go, use `json.Decoder.UseNumber` when
decoding into an interface.

The calculator subtracts the personal deduction automatically. It sums each
allowance type before applying its cap. The donation cap is 100,000 baht.
Taxable income has a floor of zero. Each rate applies only within its bracket.
The calculator uses integer satang and rounds half a satang up.

| Taxable income in baht | Rate |
| --- | ---: |
| Up to 150,000 | 0% |
| Above 150,000 through 500,000 | 10% |
| Above 500,000 through 1,000,000 | 15% |
| Above 1,000,000 through 2,000,000 | 20% |
| Above 2,000,000 | 35% |

## Calculate a CSV batch

`POST /tax/calculations/upload-csv` accepts one file named `taxes.csv`
in the `taxFile` part. Use the header `totalIncome,wht,donation` in that
order, followed by at least one complete record. The
[example file](examples/taxes.csv) has three filings.

```sh
curl -sS http://127.0.0.1:8080/tax/calculations/upload-csv \
  -F 'taxFile=@examples/taxes.csv'
```

K-Tax validates the full batch before reading the deduction settings.
Every row uses the same snapshot. The `taxes` array preserves input order.
Each row contains `totalIncome`, `tax` and, when applicable, `taxRefund`.
An invalid record rejects the entire batch.

The parser accepts [CSV quoting](https://www.rfc-editor.org/rfc/rfc4180#section-2)
with CRLF or LF endings. Empty fields and blank records are invalid.
Use [multipart form data](https://www.rfc-editor.org/rfc/rfc7578#section-4)
with a [valid boundary](https://www.rfc-editor.org/rfc/rfc2046#section-5.1.1).
For unambiguous part names, K-Tax rejects asterisks in the multipart
`Content-Type` and part `Content-Disposition` headers.

## Change the deduction settings

Both endpoints require [HTTP Basic authentication](https://www.rfc-editor.org/rfc/rfc7617).
Each request changes one setting, leaving the other untouched. These examples
change subsequent calculations. When curl prompts for a password, enter the
one you chose at startup.

| POST path | Initial value | Allowed amount in baht | Response field |
| --- | ---: | --- | --- |
| `/admin/deductions/personal` | 60,000 | Above 10,000 through 100,000 | `personalDeduction` |
| `/admin/deductions/k-receipt` | 50,000 | Above 0 through 100,000 | `kReceipt` |

```sh
curl -sS --user adminTax http://127.0.0.1:8080/admin/deductions/personal \
  -H 'Content-Type: application/json' -d '{"amount":70000}'

curl -sS --user adminTax http://127.0.0.1:8080/admin/deductions/k-receipt \
  -H 'Content-Type: application/json' -d '{"amount":70000}'
```

The settings already exist and do not have entity tags. Under
[HTTP preconditions](https://www.rfc-editor.org/rfc/rfc9110#section-13),
`If-Match: *` permits an update. An explicit `If-Match` tag or
`If-None-Match: *` returns 412 without saving. A wildcard combined with
other values returns 400. The calculation endpoints are stateless.

## HTTP behavior

Use UTF-8 [JSON](https://www.rfc-editor.org/rfc/rfc8259) with exact field
names. Duplicate and unknown fields are rejected. POST bodies must be
uncompressed and at most 1 MiB, including multipart framing. Responses
use [Cache-Control: no-store](https://www.rfc-editor.org/rfc/rfc9111#section-5.2.2.5).

Application errors use [Problem Details](https://www.rfc-editor.org/rfc/rfc9457)
with `Content-Type: application/problem+json`. For example, invalid input
returns HTTP 400 with `{"status":400,"title":"Bad Request"}`.

| Status | What to check |
| --- | --- |
| 400 | Check field names, amounts, CSV rows and conflicting request headers. |
| 401 | Supply exactly one valid Basic authorization field. |
| 404 / 405 | Check the exact path and the methods listed in `Allow` for a 405. |
| 408 | The server timed out reading the request body. |
| 412 | The requested update failed a precondition. |
| 413 | Reduce the request size or split the CSV into smaller batches. |
| 415 | Check `Accept` for the required media type or `Accept-Encoding` for supported encodings. |
| 500 / 503 | Inspect service logs and check database connectivity and readiness. |

## Run checks

```sh
go mod verify
go mod tidy -diff
go vet ./...
go test -race -count=1 ./...
```

To include PostgreSQL tests, start Compose and run the following in the
test terminal. Use a disposable local database. The tests create and
remove isolated schemas. The deadline tests use `pg_stat_activity` to
confirm that PostgreSQL received the intended statement before the client
deadline expired. Leave activity tracking enabled and use a role that can
see its own sessions.

```sh
export TEST_DATABASE_URL='postgres://postgres:postgres@127.0.0.1:5432/ktaxes?sslmode=disable'
go test -race -count=1 ./...
```

Continuous integration (CI) checks the executable inside the image.
To repeat the check locally, use the name of the running Compose project.
The example assumes the default directory name `k-tax-api`.
Create `ci_check` once on the local development instance.

```sh
docker compose exec -T postgres createdb -U postgres ci_check
docker build -t k-tax-api:ci .
TEST_COMPOSE_PROJECT=k-tax-api go test -count=1 -timeout=90s ./integration
```

The test starts a read-only container with no Linux capabilities, sends
SIGTERM during a calculation, verifies the completed response and checks the
exit status. It removes its own container.

## Operate the service

Build the executable with `go build -o k-tax-api .` or build the non-root
image with `docker build -t k-tax-api .`. The image runs as UID 65532, uses
the same four required variables and supports a read-only filesystem.

*   The native process listens on `127.0.0.1` by default. Set `BIND_HOST`
    to a literal IPv4 or IPv6 address without a zone when needed. The image
    sets `0.0.0.0` inside the container. Restrict published ports and the admin
    routes. Terminate HTTPS at a trusted proxy before sending Basic credentials.
*   Provide credentials through a secret manager. Use a PostgreSQL TCP endpoint
    reachable from the service. Both URL and keyword connection strings work.
    Prefer `sslmode=verify-full` with a trusted CA for production. TCP defaults
    to `localhost` and `sslmode=require` unless overridden. Local Compose uses
    `sslmode=disable`. Unix sockets and mixed plaintext/TLS fallback modes
    such as `prefer` and `allow` are rejected.
*   Startup needs permission to create the `deductions` table and to run
    `SELECT`, `INSERT` and `UPDATE`. Initialization uses a five-second
    deadline. Each process limits its SQL pool to ten open connections and
    each request query to two seconds. An interrupted update can have an
    uncertain outcome. Check the stored setting before retrying.
*   Use `GET /livez` to check the process and `GET /readyz` to check that the
    policy can be read. Both also support `HEAD`. A healthy probe returns 200,
    or 304 for `If-None-Match: *`. A failed database check returns 503.
*   Allow more than 20 seconds before forcing termination. On SIGINT or
    SIGTERM the server stops accepting requests and allows up to 20 seconds
    for active ones to finish before closing the database pool.
