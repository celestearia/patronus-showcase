# Spike NN — <Title> (PROPOSAL)

**Spike ID**: `spike_NN_<topic>`
**Status**: PROPOSED — awaiting Project Lead approval to build the harness
**Depends on**: <prior spike / ADR, or "—">

> [!NOTE]
> This is a **plan**, per the plan-before-build protocol. No harness code exists yet.

---

## 1. Objective

What one decision or risk does this spike resolve? Two or three sentences.

## 2. Hypotheses under test

| # | Hypothesis | Why it matters |
| :-- | :-- | :-- |
| H1 | <falsifiable claim> | <consequence for the build> |

## 3. Method

- **Fixtures** (`fixtures/`): <the minimal realistic inputs>.
- **Procedure**: <what the harness does, step by step>.
- **Measurement**: <how results are scored, not eyeballed>.

## 4. Success criteria

- <objective, checkable outcome>
- Runs from a clean environment via a pinned `requirements.txt`.

## 5. Prerequisites & risks

- <models to pull, services to run, data needed>.
- <the main risk and how the spike guards against it>.

## 6. What this de-risks for the build

Which build step this unblocks, and what would have gone wrong without it.

---

<!--
On completion, convert this proposal into a report:
- Status → "Completed" with an honest scope statement of what was/wasn't proven.
- Add "## Empirical Proof" with the actual (reproducible) log output.
- Add "## Findings & Takeaways".
- Update the Docs/spikes/README.md index row.
-->
