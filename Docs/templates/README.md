# Document Templates

Canonical skeletons for Project Patronus documents. Every new document MUST start
from the template for its type so structure and metadata stay uniform across the
repository (see `Docs/conventions.md` §3.7).

| Type | Template | Lives in |
| :-- | :-- | :-- |
| Architecture Decision Record (keystone only) | [`adr.md`](adr.md) | `Docs/adr/` |
| Technical spike (proposal → report) | [`spike.md`](spike.md) | `Docs/spikes/spike_NN_<topic>/README.md` |

Adding a new document *type*? Add its template here first, then reference it from
`Docs/conventions.md` §3.7 before authoring the first instance.
