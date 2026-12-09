# Provider key entitlements — UI mockup

Open `index.html` in a browser. The three tabs are clickable and can be deep-linked:

- `index.html#keys` — Admin → **Provider keys** catalog
- `index.html#rule` — Model Access rule editor, new **Provider keys** step
- `index.html#group` — Admin → Group detail, **group → role → provider key**
- `index.html#user` — Admin → User detail, **Provider key entitlements**

Screenshots:

- `provider-keys.png`
- `rule-editor.png`
- `group-detail.png`
- `user-entitlements.png`

## What the mockup is testing

The order is deliberate: an admin first defines and provisions a provider key alias, then a rule uses it, then a per-person override can grant it.

### Screen 1 — Admin → Provider keys

- A provider-level catalog, separate from rules.
- Shows provider, alias, purpose, Vault alias ref, status, rotation owner, and usage.
- Includes an **Alias assignments — group → key** table, e.g. `openai-eng` SSO group → OpenAI Daybreak, and direct overrides → OpenAI Daybreak.
- Never shows or accepts secret material.
- “Add alias” creates the entitlement definition and an ops provisioning task; the key is written to Vault and the Vault Secrets Operator renders the ring the gateway mounts.

### Screen 2 — Rule editor → Provider keys

This mirrors the current six-step create-role wizard and inserts Provider keys as step 6, moving Review to step 7:

1. Role name
2. Default role
3. Models
4. Assign cost centers or groups
5. Budget and token limit
6. **Provider keys (new)**
7. Review

The mockup uses the existing modal title, progress bar, and Back / Cancel / Next actions rather than inventing a different stepper.
- One row per provider:
  - OpenAI: default or Daybreak.
  - Anthropic: default or a provisioned alternate workspace key.
  - Vertex/Gemini: default GCP ADC only. Alternate credential profiles are shown disabled and marked out of scope for the key-alias framework in this phase.
  - Curvebender/GLM: default or a provisioned alternate key.
- The step explains that key selection does not grant model access or budget.
- A warning covers the Responses/Conversations project-switch caveat.
- A side panel previews the effective key per provider.
- Aliases that are not provisioned and verified in the rendered ring are not selectable.
- The side panel shows the explicit mapping, e.g. `openai-eng` SSO group → OpenAI Daybreak and `alice, bob` → OpenAI Daybreak. It states that group assignment is a snapshot; new group members are not automatic.

### Screen 3 — Group → roles and provider keys

- Shows the explicit chain: `openai-eng` SSO group → `OpenAI Engineering` role → OpenAI Daybreak.
- Lists roles assigned to the group, the provider-key mapping for the group, and sample members.
- Shows inherited keys and direct overrides per member.
- Repeats the snapshot caveat: new group members are not automatically assigned.
- “Why this screen” explains group → role and role → key as separate steps.

### Screen 4 — User → Provider key entitlements

- Shows inherited role entitlement and direct per-person override separately.
- Effective key is shown per provider.
- A direct override can grant Daybreak without creating a special role.
- If the role already grants Daybreak, the UI shows it as inherited and not individually revocable.
- Includes the stored Responses/Conversations warning.

## UI questions this exposes

1. Should a direct override be able to **revoke** an inherited entitlement, or only grant? The current design is grant-only.
2. Should the Provider keys page be read-only, or should admins be able to create alias metadata?
3. Who owns key provisioning and rotation: platform ops, security, or the provider owner?
4. Should the rule wizard show the effective key preview per user/group, or only per rule?
5. Should the UI expose the Vault alias ref, or only status, rotation owner, and last rotation?
6. Do we need a separate “Provider keys” nav item, or should it live under Model Access?
7. For multiple aliases per provider later, how should precedence be shown in the UI?

## Relationship to issue #174

This mockup is the top-down UI companion to the design in:

`docs/design/provider-key-entitlements.md`

It assumes the design decisions in issue #174:

- metering owns the entitlement and returns the key alias on the existing callout (`main:default` when there is no entitlement, otherwise `ratelimit:<alias>`);
- one key per provider/alias, shared by everyone entitled, in a credential ring per provider chain so a class-name lookup can never reach another provider's key;
- role entitlements plus per-person overrides;
- provider-scoped entitlements;
- no key material in metering or the dashboard;
- Vault is the interim system of record for key material, rendered into the gateway's credential ring by the Vault Secrets Operator;
- no gateway rebuild and no upstream gateway change: the deployed gateway already resolves a metering-supplied alias against the ring;
- Vertex/Gemini keeps its GCP ADC path and is out of scope for the key ring in this phase.
