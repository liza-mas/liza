# Code Planning Examples

For specialized code planners, read when one of these cases is in front of you.
The rules belong to the role prompt, [Reference-First Authoring](reference-first-authoring.md)
and [Acceptance Evidence](acceptance-evidence.md). Names, paths and commands are illustrative.

## Shared file

A master gives each shared file one writer. A specialized planner may give it
several, ordered unless their edits commute.

Two required behaviors change one function, `check_access`, and the order of its
branches decides which refusal a caller sees. The edits do not commute, so the
second task depends on the first. They are independent concerns, not one
deliverable, so they stay two tasks. The plan below omits its other required
sections (compliance matrix, reality probes).

````markdown
# Access refusals plan

## Source References
Source revision: "0123456789abcdef0123456789abcdef01234567"

### Direct References
- "access": "specs/access.md#Refusals"

### Obligation Coverage
- "AC-expired" -> "access"
- "AC-suspended" -> "access"

## Task 1: Refuse expired sessions

Owns `src/access` and `tests/access`. Adds the expiry branch to `check_access`.
At base the new test fails because an expired session is accepted.

### Acceptance Contract

```json
{
  "version": 1,
  "manifest": "acceptance/access-expired.json",
  "obligations": ["AC-expired"],
  "validation": ["run-tests tests/access --only expired"],
  "timeout_seconds": 120
}
```

## Task 2: Refuse suspended accounts first

Owns `src/access` and `tests/access`. Depends on Task 1: the suspended branch must
come before the expiry branch Task 1 adds. The proof uses an account that is both
suspended and expired; before this task it is refused as `session_expired`.

### Acceptance Contract

```json
{
  "version": 1,
  "manifest": "acceptance/access-suspended.json",
  "obligations": ["AC-suspended"],
  "validation": ["run-tests tests/access --only suspended"],
  "timeout_seconds": 120
}
```
````

Each output selects its own task heading. A bare plan path would be refused here,
because the plan declares two contracts. When your tools section asks for
`validation_prerequisites` or `runtime_inputs`, add them; this example comes from a
run that does not.

```json
[
  {
    "desc": "Refuse expired sessions",
    "done_when": "The expired-session test passes: check_access answers session_expired.",
    "scope": "src/access, tests/access and the manifest. Excludes suspended accounts.",
    "spec_ref": "specs/access.md#Refusals",
    "plan_ref": "specs/plans/access/plan.md#Task 1: Refuse expired sessions",
    "validation": ["run-tests tests/access --only expired"]
  },
  {
    "desc": "Refuse suspended accounts before any other refusal",
    "done_when": "The suspended-account test passes: a suspended account with an expired session is answered account_suspended.",
    "scope": "src/access, tests/access and the manifest. Excludes the expiry rule.",
    "spec_ref": "specs/access.md#Refusals",
    "plan_ref": "specs/plans/access/plan.md#Task 2: Refuse suspended accounts first",
    "validation": ["run-tests tests/access --only suspended"],
    "depends_on": ["0"]
  }
]
```

**When the edits commute.** Two tasks each add their own key to one message table.
Omit `depends_on` and state why in the plan: "Tasks 3 and 4 both edit
`src/messages`. Each adds one new key, keeps the other's entries, claims no common
key or position, and needs nothing the other initializes."

## Missing interface decision

The product spec settles the behavior: an import with rejected rows succeeds and
reports them. The architecture says the importer "returns rejected rows to its
caller" but leaves the form of that result open. Only this scope's task would
implement it, yet callers depend on it, so the architect owns it:

```
§BRAND_BINARY_NAME§ mark-blocked import-plan --agent-id code-planner-1 --json \
  --reason "Importer scope leaves the interface of the rejected-row result open. Owner: architect (specs/arch/import.md, scope Importer). Affects every import task." \
  --questions "In what form does the importer return rejected rows to its caller?"
```

Do not choose a form in the plan, even one labelled as an assumption.

Had the product spec not said whether a partial import succeeds, that policy would
be the human's, not the architect's: block with
`--human-action "Decide whether an import with rejected rows succeeds"`.

By contrast, "errors name the row number" bounds the message: its wording and the
helper that builds it are the planner's to allocate.

## A check that can fail

Task: document the export row limit.

- Rejected: `docs/export.md` contains "limit". Run at base, it already passes,
  because an unrelated paragraph mentions a rate limit. It proves nothing.
- Accepted: the "Row limit" section of `docs/export.md` states 50,000 rows. Run at
  base, it fails because the section does not exist, which is what the task adds.

Bound the assertion to the section or behavior that changes, so unrelated text
cannot satisfy it later. For code, the failure must be the missing behavior
("accepted, want session_expired"), not a test that does not compile.
