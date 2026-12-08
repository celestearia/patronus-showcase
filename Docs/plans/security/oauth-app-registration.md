---
status: proposed
date: 2026-07-27
deciders: Project Lead
supersedes:
superseded-by:
---

# OAuth and App Registration Plan

## Status

`proposed`. Current as of 2026-07-27 based on official Microsoft and Salesforce documentation.
Provider requirements can change; refresh this plan before implementation.

## Goal

Define how Patronus will register and govern OAuth application access for Outlook, Salesforce, and
future external clients without weakening the local/private posture or ADR-0015 capability contract.

## Architecture

OAuth/app registration belongs to Admin Settings and the Go gateway. Browser-visible Chat never
holds external provider tokens. The gateway owns operator authorization, confirmation, and audit.
Provider access tokens are stored only in the component that needs them, preferably in-memory or OS
keychain-backed, and never logged, returned to Chat, or sent to the model.

## Global Rules

- Prefer delegated user authorization over broad app-only access for v1.
- Request the smallest provider scopes that prove the source/tool path.
- New clients default to installed-but-disabled.
- Live reads are zone-gated; outbound or mutating operations require human confirmation.
- Refresh tokens, if used, must support rotation and recovery.
- Tokens are never rendered after entry, never placed in the corpus, and never included in logs.
- Provider scopes map to the internal MCP operation registry; provider permission alone never means
  the model can act.

## Outlook / Microsoft Graph

### Recommended v1 Path

- App type: Microsoft Entra application registration for local/admin use.
- Flow: Authorization code with PKCE through MSAL where possible.
- Permissions: delegated permissions only for initial live connector validation.
- Starting scopes to validate: `User.Read`, `Mail.Read`, and `offline_access` only if refresh is
  needed. Add send scopes only when email send capability is approved and ADR-0015 confirmation is
  implemented.
- Redirect URI: local redirect suitable for the chosen MSAL app type and Admin origin; production
  server mode must use HTTPS.

### Admin Settings Fields

| Field | UI behavior |
| :-- | :-- |
| Tenant id | Text input, optional for single-tenant mode. |
| Client id | Text input. |
| Redirect URI | Read-only generated default plus edit action. |
| Granted scopes | Read-only chips from provider response. |
| Token status | `not configured`, `authenticated`, `expired`, `revoked`, `blocked`. |
| Consent status | Shows whether admin consent is required/granted. |
| Refresh support | Shows enabled/disabled and last refresh result. |

### Security Notes

- Microsoft documents authorization-code flow for delegated user access and optional refresh-token
  renewal, and requires app registration with application id, redirect URI, and credentials only
  for confidential clients.
- Microsoft recommends authorization code with PKCE for SPA/client-side scenarios; implicit grant
  is not recommended.
- External-tenant deployments may need admin consent before users can grant permissions.

## Salesforce

### Recommended v1 Path

- Prefer Salesforce External Client Apps for new OAuth setup; Salesforce documentation indicates
  new Connected App creation is restricted as of Spring '26 and recommends External Client Apps for
  new work.
- Flow: authorization code with PKCE.
- Scopes: start with read-oriented API access required for the connector proof. If refresh is
  needed, include the provider refresh/offline scope and implement rotation.
- Policies: require PKCE, enable refresh-token rotation, set refresh-token TTL, and enforce refresh
  token IP allowlist when using live access.
- OAuth user access: admin-approved users only where available; avoid "any API client" style
  bypasses.

### Admin Settings Fields

| Field | UI behavior |
| :-- | :-- |
| Org login URL | Text input with environment selector (`production`, `sandbox`). |
| Client id / consumer key | Text input. |
| Client secret | Write-only if the app type can protect a secret; not used for public local clients. |
| Callback URL | Generated local/admin redirect plus copied value for Salesforce setup. |
| Granted scopes | Read-only chips. |
| Refresh rotation | Locked-required indicator once enabled. |
| IP allowlist | Trusted-zone/IP summary, with warning if missing. |
| Token status | `not configured`, `authenticated`, `expired`, `rotated`, `revoked`, `invalid_grant`. |

### Security Notes

- Salesforce External Client App OAuth settings include callback URL, scopes, PKCE, refresh-token
  flow settings, refresh-token rotation, and refresh-token IP allowlist controls.
- Salesforce's 2026 guidance emphasizes PKCE, refresh-token rotation, absolute/idle TTL, and IP
  binding/allowlist controls for Connected Apps and External Client Apps.
- Refresh-token rotation requires client logic to replace the stored refresh token after each
  refresh and recover cleanly from `invalid_grant`.

## Future Clients

Future clients follow the same registration template:

1. Provider identity: name, tenant/org/account, environment, app/client id.
2. Redirect/callback shape.
3. Requested scopes.
4. Granted scopes.
5. Token storage class: in-memory, OS keychain, encrypted local secret, or unsupported.
6. Operation registry mapping.
7. Confirmation and audit policy.
8. Revocation and rotation support.

## MCP Operation Mapping

OAuth scopes feed capabilities only through server-declared MCP operations:

```json
{
  "client_id": "salesforce",
  "provider_scope": "api",
  "operation_id": "salesforce.case.read",
  "risk_class": "live_read",
  "allowed_surface": "admin",
  "required_role": "operator",
  "posture_gate": "trusted",
  "confirmation_policy": "confirm_in_strict_or_unknown",
  "audit_event_name": "mcp.operation_invoked"
}
```

## UX Flow

1. Operator opens `Settings > MCP Clients`.
2. Selects provider and sees required setup values.
3. Copies redirect/callback URL into the provider admin console.
4. Enters client id and optional secret.
5. Starts provider auth from Admin.
6. Admin shows returned scopes and token status.
7. Operator reviews individual operations before enabling them.
8. Enabled operations appear in the operation registry and audit view.

## Verification Plan

- Unit tests for token redaction in all Admin responses and logs.
- Integration fixture for expired/revoked token states.
- Rotation fixture for Salesforce refresh-token replacement and `invalid_grant` recovery.
- Scope-diff fixture showing newly granted provider scopes do not auto-enable MCP operations.
- Route tests proving Chat cannot read provider configuration or token status.

## Official References Checked

- Microsoft Graph delegated user access: <https://learn.microsoft.com/en-us/graph/auth-v2-user>
- Microsoft Entra app registration: <https://learn.microsoft.com/en-us/entra/identity-platform/quickstart-register-app>
- Microsoft redirect URI guidance: <https://learn.microsoft.com/en-us/entra/identity-platform/reply-url>
- Microsoft MSAL auth flows: <https://learn.microsoft.com/en-us/entra/msal/msal-authentication-flows>
- Salesforce External Client App OAuth settings: <https://help.salesforce.com/s/articleView?id=sf.configure_external_client_app_oauth_settings.htm&language=en_US>
- Salesforce connected app OAuth policies: <https://help.salesforce.com/articleView?id=connected_app_manage_oauth.htm>
- Salesforce OAuth tokens and scopes: <https://help.salesforce.com/s/articleView?id=sf.remoteaccess_oauth_tokens_scopes.htm&language=en_US&type=5>
- Salesforce PKCE guidance: <https://help.salesforce.com/s/articleView?id=005316703&language=en_US&type=1>
- Salesforce refresh-token rotation guidance: <https://help.salesforce.com/s/articleView?id=005316711&language=en_US&type=1>

## Not in This Plan

- Provider-specific production approval with [vendor] IT.
- Legal/compliance approval for live Salesforce or Outlook access.
- React component implementation.
