# Software example — checking a parcel label

All data is fictional. This private preview goes to the authorized owner.

## Public guide and brief

“Help the Parcel team test label printing. Preview only.” The existing
`demo/parcel` project (`p7`, version 4) has no description or applicable
defaults. Its only selection is Post's optional public Help guide
(`factile://post/help`, link `h1`, `stable` at `rev6`). The owner reads
`/library/help/print` through the project.

```markdown
---
type: Guide
---
In Parcel, choose Print label to print a shipping label.
```

## Additional engineering inputs

- In `/work/web` at `c08de12`, `README.md` recommends `make test` for labels.
  The Makefile has no such target. `make labels` runs `tests/labels` against
  the schema pinned for compatibility in `labels.lock` at `a13b210`.
- The owner reads `/labels` directly from the private Library entry
  `Label Checks` (`k8`). The catalog lists Demo Docs as its Cloud maintainer
  and one link, `b2`, to `factile://demo/checks` on stable at `rev5`.

```markdown
---
type: Guide
---
Web sends label requests to Print. Run make labels in Web before review.
```

## Worked preview

Concept revisions after @ abbreviate SHA-256. No changes have been made.

### Public guide only

Parcel users can print labels (`/library/help/print@1d8cbc9745db`,
`factile://post/help`, link `h1`, `stable` at `rev6`). Keep Help for that
workflow. Post maintains it. It omits contributor checks. Locate an
authorized test guide or build target before suggesting changes.
Library coverage remains unknown.

### With engineering evidence

**Confirmed.** The brief requests a preview for the Parcel team.

**Observed.** Web asks Print for a label (Library `/labels@75d0520002ab`,
`factile://demo/checks`, link `b2`, `stable` at `rev5`). At Web `c08de12`,
`Makefile` runs `tests/labels` via `make labels`. The `make test` target
in `README.md` is missing.

**Inference.** A newcomer could get stuck on that command. First trace the
request test and verify the schema against `labels.lock` (`a13b210`).

**Open.** Can the teammate read the guide and clone Web? Who reviews the
README correction?

- **Owner.** Already has both guides and Web. Leave `/work/web` unchanged.
  Separately suggest replacing `make test` with `make labels` in
  `README.md` at `c08de12` through Web's Git review. Maintainer unknown.
- **Parcel team.** Today the project offers only Help. After verifying who
  may see the project metadata and guide name, offer Label Checks alongside
  Help. Connected reads require online access and source permission. The
  local test needs a permitted Web checkout, Make and the pinned schema.
- **Others.** Public Help stays unchanged. No access or policy changes.

**Selection.** Preview online with
`factile project setup demo/parcel --input - --json` without a checkout.
An authorized owner or administrator can add the existing entry after
approval. Keep it optional since Web contains the test. Follow the approved
`stable` channel as it advances. Demo Docs retains responsibility for the
guide, with independent human review in Cloud.

```json
{"project_id":"p7","add":[{"knowledge_base_id":"k8","relation":"uses","policy":"follow","required":false}]}
```

**Introduction.** After confirming the audience and obtaining separate
approval, an authorized editor can fill the empty description in Cloud
using **Edit project**.

> Parcel prints shipping labels. Start by finding how to check a label request.

**Correction.** “Only check the Web schema pin.” Focus on `labels.lock`
and its use by the test. Defer the README change and guide selection.
Revise the proposed introduction.

> Start by verifying the schema version used by the label test.

**Separate rerun of the original request.** The project now uses `k8` and
the queue shows pending proposal `q3` to add the pin check to the mounted
`/library/checks/labels` on link `b2` at `rev5`. Reuse the selection. Report
`q3` without resubmitting. Readers still see the approved guide.
