> **Partly superseded 2026-10-05 by [ADR-0017](../../adr/0017-identity-and-authentication.md).**
> Two things below are withdrawn rather than deferred:
>
> - **The "Admin Passcode / OAuth Escalation" modal.** There is no escalation. Admin access is a
>   property of the signed-in account's role, so the badge appears only for a role that carries
>   `admin.access` and clicking it switches surface with no credential prompt in between.
> - **Profile Info as its own store.** Display name, email and role now belong to the `users` row the
>   Access section administers. The settings sheet's Profile tab still edits the FSE's own
>   `fse_profiles` details (territory, service pod, sign-off identity), but it is no longer the
>   authority on who somebody is.
>
> Everything else in this document — the sheet's IA, its tabs, the audit event — stands.

# Design Proposal — Reconciled User Settings & Admin Workspace Navigation

> **Status:** Reconciled Design Proposal  
> **Location:** `Docs/plans/design/user_settings_and_admin_navigation.md`  
> **Governed by:** [`../../conventions.md`](../../conventions.md), [`admin-settings.md`](admin-settings.md), and [`../../adr/0015-llm-capability-contract.md`](../../adr/0015-llm-capability-contract.md)

---

## 1. Executive Summary & Design Alignment

Reconciled the User Settings Information Architecture based on project governance contracts:
- **Governed Answer Presentation:** Answer formatting is non-freeform, governed strictly by `0015-llm-capability-contract.md` (Structured Problem Statement, Grounded Evidence, FSE Step-by-Step Procedure, Safety Warnings).
- **In-Chat Controls:** Verbosity controls belong in the Chat Box bar; Appearance/Theme toggling belongs on the header shell button.
- **Reconciled User Settings Focus:** Dedicated to **Profile Info**, **Session Cache Settings**, **Memory Settings**, and **Mass Deletion & Archival of Chat Threads**.

---

## 2. Architecture & Navigation Flow

```mermaid
flowchart TD
    UserShell["Patronus User Chat Shell"] -->|Click Profile Avatar| UserSettings["User Settings Sheet (Modal / Slide-Over)"]
    UserShell -->|Click Shield [ADMIN] / Cmd+Shift+A| AuthCheck{"Admin Privilege Check"}
    
    UserSettings -->|Tab 1| ProfileInfo["Profile Info (FSE Identity, Region, POD ID)"]
    UserSettings -->|Tab 2| CacheSettings["Session Cache Settings (Retention, Purge)"]
    UserSettings -->|Tab 3| MemorySettings["Memory Settings (Semantic Recall, Disclosure)"]
    UserSettings -->|Tab 4| ThreadMgmt["Mass Deletion & Archival (Bulk Thread Actions)"]
    
    AuthCheck -->|Authorized Admin| AdminSpace["Admin Control Room (/admin)"]
    AuthCheck -->|Unauthorized User| EscalationModal["Admin Passcode / OAuth Escalation"]
    EscalationModal -->|Successful Auth| AdminSpace
```

---

## 3. Reconciled User Settings Information Architecture

The User Settings slide-over sheet is structured into 4 focused categories:

### 👤 Section 1: Profile Info
- **FSE Identity & Credentials:** Display Name, Email, Role (`Field Service Engineer` / `Lead FAS`).
- **Territory & Region:** Assigned Field Service Region (e.g. `North America East`, `EMEA West`).
- **Service POD ID:** Default POD Generator identifier for Arbor instrument service logins.

### ⚡ Section 2: Session Cache Settings
- **Transient Search Cache Cap:** Maximum local vector cache size (Default: 500 MB).
- **Cache Retention Policy:** Auto-expire cached retrieval snippets (`24 Hours`, `7 Days`, `Never`).
- **Purge Transient Cache:** Instant button to flush local temporary session caches without affecting saved case histories.

### 🧠 Section 3: Memory Settings
- **Semantic Memory Recall:** Toggle per-user semantic memory across sessions (remembers past instrument configurations and recent FSE notes).
- **Entity Disclosure Level:** Control entity disclosure depth for customer accounts and case numbers (Full Disclosure vs Anonymized Client ID).
- **Context Window Buffer:** Select active context memory depth (Default: 16k tokens).

### 🗑️ Section 4: Mass Deletion & Archival of Chat Threads
- **Bulk Thread Management:** Multi-select interface listing historical chat trajectories with search and date filter.
- **Bulk Actions:**
  - **Archive Selected Threads:** Move inactive trajectories to cold archive.
  - **Mass Delete Selected Threads:** Permanently delete selected chat histories with confirmation modal.
  - **Export Selected Threads:** Download selected trajectories in Markdown / JSON.

---

## 4. Admin Space Navigation Proposal

### 1. Visual Navigation Launcher (Header Badge)
- Positioned in the top navigation bar next to the user status indicator.
- Renders a **Cyan-Shield Icon** labeled `[ADMIN WORKSPACE]` with a live cleaner status indicator pill (`READY`).

### 2. Keyboard Navigation Shortcut
- **macOS:** `Cmd + Shift + A`
- **Windows / Linux:** `Ctrl + Shift + A`
- Triggers instant transition to the Admin Workspace.

### 3. Role-Based Security & Audit
- **Admin Privilege Check:** Validates session privileges via `pkg/api/local_session.go`. Un-elevated sessions prompt for Admin Passcode / OAuth escalation.
- **Audit Logging:** Every admin access transition records event `admin.navigation.access` in `pkg/audit`.
