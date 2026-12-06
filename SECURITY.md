# Security policy

safefile exists to make reading untrusted files safe, so we treat any way
around its protections as a security bug.

## Reporting a vulnerability

Please report it privately, not in a public issue:
[open a security advisory](https://github.com/golibco/safefile/security/advisories/new).

Include the version, a file or input that shows the problem, and what you
expected to happen. Please give us a chance to fix it before you share it
publicly.

## In scope

- Getting past a default protection: path traversal through `safefile.Open`
  or `ReadFile`, a limit that does not hold, a spoofed or binary file that is
  accepted, formula escaping that can be bypassed, and the like.
- A panic, a hang, or memory or CPU use far beyond the configured limits,
  caused by a crafted CSV or .xlsx file.
- A crafted .xlsx file that makes the reader follow a link outside the file,
  expand XML entities, or read a macro-enabled workbook without
  `AllowMacros`.

## Out of scope

- Problems that need a protection to be turned off first (for example a
  negative limit, or `Escape: csv.EscapeNone`).
- Spreadsheet applications themselves, such as Excel dropping a leading quote
  when it saves a file.
- What happens to values after safefile returns them. Use query parameters
  for SQL and escape output for HTML and shells.

## Supported versions

Security fixes go into the latest release.
