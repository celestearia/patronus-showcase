# Design Proposal — Admin Plane Information Architecture

**Status**: IMPLEMENTED — all six steps of §4 are built; §1.5 and §1.6 record what the merges exposed
**Date**: 2026-10-03
**Relates to**: [Admin Settings](../../plans/design/admin-settings.md) (the settings surface this reorganises),
[layout.md](../ui/layout.md) (Layer 5 spacing the new sections must obey),
[detector-notices.md](../ui/detector-notices.md) (the design gate every change here runs through)

---

## 1. The problem, measured

The operator plane has **10 sections across 2 groups**, and the groups answer no question an
operator asks:

| Group | Sections |
| :-- | :-- |
| System | Document cleaner, Sources, Storage, File servers, O365 / Salesforce, DB health, Models, Monitoring |
| Service | Accounts & roles, Configuration |

Nothing explains why *Models* is System and *Configuration* is Service. The split is
historical, not conceptual.

### 1.1 The same payload, rendered in three tabs

Measured by which client function each section calls:

```
fetchAdminSettings  →  Connections, Monitoring, Configuration     3 sections, one payload
fetchCorpora        →  Document cleaner, DB health                2 sections, one payload
```

Three tabs render one API response in three framings. That is not organisation; it is one
page cut into pieces an operator has to reassemble.

### 1.2 One question, many tabs

| Question an operator actually has | Tabs they must visit |
| :-- | :-- |
| Where does my content come from? | Document cleaner, Sources, Storage, File servers, O365 / Salesforce — **5** |
| Is my corpus healthy? | Document cleaner, DB health, Storage (for its root) — **3** |
| How is this deployment configured? | Configuration, Monitoring, O365 / Salesforce — **3** |

### 1.3 Labels that repeat instead of inform

`Operator > Service > Configuration` opens a page whose first card is also titled
**Configuration**, containing *Operator settings* (which are configuration) and *Locked by
deployment* (which is also configuration). Four labels deep, no information gained. "Service"
does no work, and the card repeats the tab.

### 1.4 A duplicate introduced while building

**File servers** and **Storage** both list the cleaner's source roots. Storage supersedes it —
it measures the same roots and adds the output, corpus and database locations. The duplicate
was created when Storage was added as a new tab instead of absorbing the old one.

### 1.5 A second duplicate, created by the merge in step 2

Reported after step 2 shipped: *"Locked deployment has no structure whatsoever, information inside
it is already present in other parts of the page."* Both halves were true, and both were caused by
putting posture and settings on one page.

- **Four facts appeared twice.** The *Security posture* card derives network zone, bind address,
  admin reach and audience from the running config; the *Locked by deployment* list repeated all
  four as locked rows naming their environment variable. Separate tabs had hidden it.
- **Fourteen rows carried one sentence.** `LockedSetting.Reason` was a single string, so every row
  printed the same clause ("security floor — changing it at runtime could widen the trust
  boundary") and the row-specific parenthetical — the only part that differed — was what the
  two-column layout truncated.

**Fixed.** `Reason` is now the shared *category* and a new `Note` carries what is specific to one
row, so the surface prints the category once per group (two groups: security floors, boot-time
values) and only the note per row. The posture card names the environment variable for the four
facts it owns, and the locked list drops those keys — but only while the posture card actually
rendered, since dropping four security floors behind a card that shows a loading line would read
as "these floors do not exist". The list went from 14 undifferentiated rows to 6 + 4 grouped ones.

The general rule this yields, and the one step 4 has to honour: **merging two tabs is not finished
when both render — it is finished when no fact appears twice on the merged page.**

### 1.6 A third duplicate, exposed by putting the five tabs on one page

Step 4 confirmed §1.5's rule by immediately finding more of the same. Three sets of facts were
printed twice, and separate tabs were the only reason nobody noticed:

- **The corpus card existed twice.** *Corpus (SQLite)* on Document cleaner and *Corpora* on DB
  health both called `fetchCorpora` and both printed the primary's chunk count, dimension,
  embedding model, size and resolved path. Merged into one *Registered corpora* card: the registry
  states each corpus once, and the per-source breakdown — the only thing the cleaner's copy added —
  sits beneath it. The standalone "Chunks" metric went with it, because the registry row already
  gives each corpus its total.
- **Four cleaner facts existed twice.** Deployment's *Runtimes* card repeated the cleaner's status,
  its degraded reason, the vision model and the worker count, all of which the Cleaners stage's
  *Service status* card already showed. The card is deleted; its one unique fact, the writable-output
  probe, moved to *Service status*, and Ollama reachability stayed in Runtime where *Model roles*
  reports it. Deployment now holds **nothing that is merely measured**, which is what makes the
  Runtime/Deployment split mean something.
- **Two headings read the same word.** The Storage stage's sub-group *Corpus* (where corpora live on
  disk) collided with the pipeline's fourth stage, also *Corpus*, the moment both landed on one page.
  Renamed *Corpus files*.

Card titles renamed so none repeats its stage: *Content sources* → **Providers**, *Cleaners* → **Run
a cleaner**, *Cleaner service* → **Service status**, *Storage locations* → **Locations**, and
*Accounts & roles* → **Roles & permissions** (the card edits roles, so it is named for that).

> **Amended 2026-10-05 by [ADR-0017](../../adr/0017-identity-and-authentication.md).** This section
> read "nothing maps a person to a role yet, which the *Assigning people* card states". Both halves
> are now false: the *Assigning people* placeholder is replaced by a **People** card holding the real
> directory, and a role is assigned there. The Access section therefore answers its question — *who
> can do what?* — with two cards: **Roles & permissions** (what a role may do) and **People** (who
> holds which role). That is still one fact per card, which is what this document asks for.

**Two lists of stages is a wart, so it is tested, not trusted.** The rail is data and the bands are
JSX; dropping a stage from either left the suite green while the other still rendered. A test pins
the join — the rail must name exactly the bands that exist, in order.

## 2. Root cause

Sections were added **per backend endpoint**, not per operator question. Each time something
became administrable it earned a tab. The navigation therefore mirrors the API surface rather
than the mental model, which is exactly why one question spans five tabs and one payload spans
three.

This is worth naming because it predicts the next regression: the TUI and the next feature will
do the same thing unless the rule changes to *a section answers a question; a card answers a
sub-question; an endpoint earns neither by existing.*

## 3. The structure (built)

Four sections, no sub-groups:

| Section | Answers | Absorbs |
| :-- | :-- | :-- |
| **Content** | What goes in, and where does it live? | Sources, Document cleaner, Storage, File servers, O365 / Salesforce, the Corpus card |
| **Runtime** | Is it working right now? | Models, DB health, the live console |
| **Deployment** | How is this configured? | Configuration, Monitoring (posture, locked floors) |
| **Access** | Who can do what? | Accounts & roles |

### 3.1 Content as a pipeline, not a list

The five absorbed sections are **stages of one flow**, and showing them as a flow is what makes
the system legible:

```
sources  →  cleaners  →  storage  →  corpus
providers   actions      locations   what answers
```

A provider feeds a cleaner, which writes to a location, which is ingested into a corpus. Today
an operator has to hold that sequence in their head while moving between five tabs; the
proposal is to draw it.

### 3.2 Why the group row goes

Four sections do not need grouping. Removing the row also removes the `Operator > Service >`
prefix, which is the specific thing that reads as bureaucracy.

## 4. Implementation order

Ordered so the cheap removals land first and the design work happens on a smaller surface.

| # | Change | Effect | Status |
| :-- | :-- | :-- | :-- |
| 1 | Delete `FileServersSection` | −1 tab, pure removal, no new code | done |
| 2 | Merge Monitoring + Configuration → **Deployment** | −1 tab, −2 redundant fetches of one payload | done, plus the §1.5 de-duplication it exposed |
| 3 | Fold O365 / Salesforce into Content as connector cards | −1 tab; they *are* sources | done |
| 4 | Build **Content** as the pipeline; move the Corpus card out of DB health | −2 tabs; DB health becomes Runtime | done, plus the §1.6 de-duplication it exposed |
| 5 | Remove the group row | removes the `Operator > Service >` prefix | done |
| 6 | Rule: a card never repeats its section's title | kills `Configuration > Configuration` | done |

Steps 1–2 removed roughly a third of the surface for very little code. **Final shape: 10 sections
across 2 groups → 4 sections, no groups.** Each tab prints the question it answers above its cards,
because a noun-labelled tab is a guess — which is how "Models is System, Configuration is Service"
survived as long as it did.

## 5. Open questions

1. **The live console** is currently pinned beside every section. That is good — an operator
   reading posture wants to see events — but it constrains the Content pipeline's width.
   Does it stay pinned, or collapse for Content specifically? **Still open**; it stayed pinned
   through step 4, and the pipeline's cards use container queries so they size to the real column.
2. ~~**Content sub-navigation**: one scrolling page with anchors, or a sub-rail?~~ **Resolved: one
   page with anchors.** The rail at the top of Content draws the flow and each step scrolls to its
   band. A sub-rail would have re-created the tab sprawl one level down, which is the defect being
   fixed. Smooth scrolling is opt-out under `prefers-reduced-motion`.
3. **The TUI** reads the same endpoints and has the same panes. If the web IA changes, the TUI's
   should follow, or the two surfaces teach different mental models. **Still open** — the TUI kept
   its own pane list through step 4, so the two surfaces now differ.

## 6. What this proposal does not do

It does not change any endpoint, permission or measurement. Every card keeps the data it has
today; what changes is which page it is on and what it is called. That is deliberate: the
surface was reorganised once already by accretion, and a reorganisation that also changes
behaviour cannot be reviewed.
