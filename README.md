# Controlled Document System for GMP

Takes procedures, instructions and forms from the first draft through the signatures to the day they apply. Everybody finds the version in force, readers confirm it, and printed copies are collected when a new version comes.

**Status:** compiled with Go 1.27.5 and checked on Windows on 22 December 2026 by an automated run through its pages, forms and API with test data, plus unit tests of the version, reading and comparison rules. Files were sent through the real upload forms. It has not been used in production and not been validated: try it with your own data first.

## Features

- **Numbers by document type**, such as SOP-014. A number is never used twice.
- **Writing in the browser** with headings, lists, steps and warnings, or an attached PDF, picture, text or office file.
- **Comments** on drafts and submitted versions. Nobody can sign while a comment has no answer.
- **Signatures** of the author, of experts and of quality, each with password. The number of signatures is set for each document type.
- **Planned first day:** a version is approved now and applies later. Until then the old one stays in force and the new one can be read.
- **What changed:** a line by line comparison with the version before.
- **Reader groups and confirmations** with a last day for each reader, overdue list and CSV export.
- **Small corrections** can keep the earlier confirmations valid.
- **Printed copies** with number, holder and place. The list shows which ones to collect.
- **Periodic reviews** by the owner, with or without a new version.
- **References between documents:** before a document is withdrawn, the ones that mention it are named.
- **Takeover** of documents that were approved on paper.
- **Check of signed content:** text and files are compared with the checksums that were signed.
- **Reports** on time to approval, rejections, reading and copies, and a JSON API that tells other systems which version applies.

## How it works

1. Quality adds document types and reader groups, and takes over the documents that exist.
2. An author creates a document, writes it and submits it to named people.
3. Experts sign that the content is right. Then quality signs. The last signer sets the first day.
4. Readers find it under My work, read it and confirm with their password.
5. For a change, an author starts a new version from the last approved text.

## Rules and formulas

- Version in force = the approved version with the latest first day that is not after today. A withdrawn document has none.
- Whoever wrote or edited a version cannot check or approve it. Each signature needs another person.
- A rejection ends the round. The author changes the draft and all signatures are needed again.
- A submitted version cannot be edited. Its checksum covers number, version, title, reason, changes, text, attached file and whether it has to be read.
- A new version must start later than the one before it, and not in the past.
- Read by = the first day of the version. Whoever joins the group, or whose group is added, on or after the day of approval gets at least the days to read from that day.
- If a version needs no new confirmation, a confirmation of the version before it counts.
- Review by = the later of first day in force and last review, plus the months of the document. If the month is shorter, it is the last day of that month.
- Reading rate = confirmed ÷ required × 100, rounded down. Closed accounts are not counted.

<!-- included -->
## Included in the application

- Setup page that creates the first administrator with a one-time code from the console
- Users with four roles, password change and an administrator page to manage them
- API tokens with their own role, which can be revoked at any time
- Audit trail of changes, with who, when and what
- Download of a backup of all records from the browser
- Pages that adapt to phones, tablets and wide screens, and a print layout
- One program file with all pages inside: no database server, no Node.js, no Docker, no third-party packages
<!-- /included -->

## Run

Needs Go 1.24 or later and nothing else.

    go run .

Open http://127.0.0.1:8089 and enter the setup code printed in the terminal. Create an account for every reader and every author, then follow the steps under My work.

| Variable | Default | Meaning |
|---|---|---|
| `ADDR` | `127.0.0.1:8089` | listen address |
| `DATA_DIR` | `data` | data folder; one running copy per folder |
| `TLS_CERT`, `TLS_KEY` | – | serve HTTPS |
| `COOKIE_SECURE` | – | set to `true` behind an HTTPS proxy |

**Backup:** the backup in the administration menu holds the records and the texts, but not the attached files. Save the folder `files` inside the data folder as well. After restoring both, "Check signed content" on the reports page shows whether a file is missing or damaged.

<!-- pages -->
## Pages

| Page | Address | Lowest role |
|---|---|---|
| My work | `/dashboard` | Reader |
| Documents | `/documents` | Reader |
| Periodic reviews | `/reviews` | Author |
| Printed copies | `/copies` | Author |
| Reader groups | `/groups` | Author |
| Document types | `/types` | Author |
| Reports | `/reports` | Author |
| Settings | `/settings` | Quality |
| Users | `/admin/users` | Administrator |
| API tokens | `/admin/tokens` | Administrator |
| Audit trail | `/admin/audit` | Administrator |
| Download backup | `/admin/backup` | Administrator |
| Public start page | `/` | none |
| Health check | `/healthz` | none |
<!-- /pages -->

## Roles

| Role | Can do |
|---|---|
| Reader | see versions in force and coming versions, confirm reading |
| Author | also see drafts and older versions, write, comment, check content, record reviews, hand out copies, see reports |
| Quality | also approve, withdraw, take over, choose reader groups, replace signers and authors, document types, settings |
| Administrator | also users, API tokens, audit trail, backup |

## API

Create a token under API tokens. A reader token is enough to look up documents.

    TOKEN=...
    BASE=http://127.0.0.1:8089/api/v1

    # is the version printed on this record still the right one?
    curl "$BASE/documents/SOP-002/check?version=1" -H "Authorization: Bearer $TOKEN"
    {"number":"SOP-002","version":1,"in_force":true,"reason":"In force from 22 Dec 2026."}

    # version in force and the next one
    curl "$BASE/documents/SOP-002" -H "Authorization: Bearer $TOKEN"

    # all documents in force or approved; q, type and department narrow the list
    curl "$BASE/documents?q=line" -H "Authorization: Bearer $TOKEN"

    # who still has to read (author token)
    curl "$BASE/readings?open=1&username=rosa" -H "Authorization: Bearer $TOKEN"

    # put a user into a reader group (quality token); sent twice, it changes nothing
    curl -X PUT "$BASE/groups/1/members/rosa" -H "Authorization: Bearer $TOKEN"

Treat every answer other than status 200 with `"in_force":true` as no.

<!-- endpoints -->
### All API endpoints

| Method | Address | Lowest role |
|---|---|---|
| GET | `/api/v1/documents` | Reader |
| GET | `/api/v1/documents/{number}` | Reader |
| GET | `/api/v1/documents/{number}/check` | Reader |
| GET | `/api/v1/readings` | Author |
| PUT | `/api/v1/groups/{id}/members/{username}` | Quality |
<!-- /endpoints -->

## Limits

- The software does not claim compliance with GMP rules, 21 CFR Part 11 or EU GMP Annex 11, and it is not validated. Your quality unit decides whether signing with a password is enough.
- A confirmation proves that somebody signed, not that they understood. Tests and training plans are not included.
- Copy number and state are not printed into attached files. The program prints a cover sheet for them.
- Attached files are not compared, searched or converted. They are not scanned for viruses.
- The program cannot stop anybody from printing or copying a page.
- The first day follows the clock and the calendar day of the server.
- No email. Open work is shown on the pages.

<!-- zenvosoft -->
## Data and security

- Data is stored in the data folder. Every change is written to disk before it is confirmed, and replayed after a crash.
- Passwords are stored as salted PBKDF2-SHA256 hashes with 600,000 rounds. API tokens are stored as hashes only.
- Sign-in is blocked for a few minutes after repeated wrong passwords, and sessions end after 12 hours.
- Forms are protected against cross-site requests, and pages are sent with a content security policy.
- The server listens on this computer only until you change `ADDR`. Turn on HTTPS before you use it over a network.
- To restore the records, save the backup as `snapshot.json` in an empty data folder and start the application. Files that the application keeps outside its records, where it has any, must be copied separately.

## Project layout

    main.go                 settings and start
    internal/domain/        records, business rules and calculations
    internal/handlers/      pages, forms, CSV exports and JSON API
    internal/platform/      storage, sign-in, audit trail and web server
    ui/templates/           HTML pages
    ui/static/              styles

Build one program file with `go build -trimpath -o bin/ .`

## About Zenvosoft

[Zenvosoft](https://www.zenvosoft.com) provides engineering and technology services for small and medium
businesses, with 20+ years of experience in software, automation and IT projects. We start with the work
your team does today, agree on a measurable result, and hand over code and documentation your team can maintain.

**What we do**

- [AI engineering](https://www.zenvosoft.com/services/ai-solutions)
- [Factory automation](https://www.zenvosoft.com/services/factory-automation)
- [Custom software](https://www.zenvosoft.com/services/custom-software-development)
- [Business automation](https://www.zenvosoft.com/services/business-process-automation)
- [Cloud and DevOps](https://www.zenvosoft.com/services/cloud-devops)
- [Data and analytics](https://www.zenvosoft.com/services/data-engineering-analytics)
- [Managed IT and security](https://www.zenvosoft.com/services/managed-it-cybersecurity)
- [Digital platforms](https://www.zenvosoft.com/services/commerce-digital-platforms)
- [SEO, technical SEO and AEO](https://www.zenvosoft.com/services/seo-technical-seo-aeo)

## Contact

Do you want this application adapted to your site, connected to your machines or ERP, or installed for you?

- Contact page: https://www.zenvosoft.com/contact
- Email: [hello@zenvosoft.com](mailto:hello@zenvosoft.com)
- Website: https://www.zenvosoft.com

## Contributors

Designed, written and maintained by **Zenvosoft**.

Copyright 2026 Zenvosoft.
<!-- /zenvosoft -->
