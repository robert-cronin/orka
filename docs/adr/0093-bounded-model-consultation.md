# 93. Test one bounded model consultation before adding model routing to a running Task

Date: 2026-12-16

## Status

Proposed for [#1495](https://github.com/orka-agents/orka/issues/1495). Reconsiders
[the closed proposal](https://github.com/orka-agents/orka/pull/1508), which never
took effect. [ADR 0073](0073-opt-in-validation-output-tail.md) concerns validation
output. This decision changes no defaults and supersedes no accepted record.

## Context

A model can complete a call successfully and still choose the wrong repair.
[Provider fallback](../../internal/llm/fallback.go) responds to call failures.
[Built-in ACP policy](../../internal/controller/acp_agent_configuration.go) rejects
model fallbacks. A different model may help at a decision point, but first it must
read enough evidence to disagree. Preparing that evidence, reading the answer
and checking it can cost more than another attempt.

A [delegated Task](../../internal/tools/delegate_task.go) can investigate with
its own Agent, tools and lifecycle. For one question that grants more autonomy
and introduces another scheduling boundary. Changing a running ACP model would
also change the [frozen runtime profile](../../internal/controller/acp_runtime_profile.go)
and its provider scope. A provider-specific advisor cannot serve every executor.
For example, [Claude's advisor](https://platform.claude.com/docs/en/agents-and-tools/tool-use/advisor-tool)
can report separate usage but reads the conversation and limits uses per turn.

## Decision

### Measure before committing to an API

Compare an inexpensive executor, a stronger executor, a second look by the
inexpensive model and one independent critique by the stronger model. Start with
fixed, approved cases. Then run paired Tasks through Codex ACP and the real
review and repair paths against a fixture forge. Include easy cases, missed
defects, stale findings and infrastructure failures. Keep any prompt compaction
change independent of the model assignment.

Charge all attempts, tool-related inference, verification, children and follow-up
repairs to the originating workload. Divide total spend by independently verified
autonomous successes. Report missing usage, latency, human intervention, severe
misses and the share of cost spent on the cheaper model. A cheaper second look
or deterministic check that achieves the same outcome wins.

Before evaluating held-out cases, set the acceptable quality loss against the
stronger executor and the required savings against the cheapest alternative that
meets that bar. Require confidence bounds to pass both and the cheaper model to
account for most inference spend. If they do not, keep the measurement work and
leave consultation disabled. A result for reviews alone justifies only a review
policy. This record does not adopt general routing or a permanent Agent schema.

### Limit the experiment

The executor may request one critique through a brokered `consult` tool. It owns
the Task, verifies the advice and alone submits a result. The advisor receives
one bounded, untrusted question and selected evidence, including independently
selected counterevidence bound to the same revision. It may challenge an
assumption or identify a missing check. It gets no tools, working directory,
persistent conversation, credentials or ability to delegate. A request to inspect
files or run a check belongs to the executor or a separately authorized child.

Start with explicitly enabled root Codex ACP Tasks and one administrator-approved
inference destination within the executor's data boundary. A matching model
prefix or vendor is insufficient. Bind the Agent, requester authority, Task,
provider identity and deployment, policy version, model, effort, evidence
classes and limits before dispatch. Require both permission to use the provider
and permission to send this data. Check these again against live authority
before sending. Deny unprovable provenance, descendants, parked continuations,
cross-namespace or cross-boundary routes and unsupported identity or transaction
modes. Never expand an executor's grants.

Project the tool only through the effective allowlist, deny list, [runtime
ceiling](0048-agent-runtime-ceilings.md) and frozen MCP configuration. Preserve
read-only workspace restrictions. The call spends money and transfers data, so
classify it as consequential even on a read-only Task. Reuse the [ACP
broker](../../internal/controller/acp_mcp_broker.go) to authenticate the active
prompt. Run one bounded provider request outside reconciliation, with separate
capacity, deadline and cancellation. Never hand the runtime another provider
credential or broaden its proxy scope. Reject saturation immediately.

After prompt authorization, use the root slot below in place of the broker's
ordinary replay and result storage. Exclude configurations requiring per-call
approval until that path can preserve the same limits and confidentiality.

### Spend a slot once

Use one controller-owned [external effect](../../internal/store/kube/external_effect.go)
per namespace and root Task UID with a dedicated kind and constant slot ID.
Bind the authenticated operation, frozen policy and canonical request with a
keyed digest. Derive the reservation envelope from immutable policy. A successful
idempotent insert does not grant permission to send.

Only the winner of a fenced, versioned `Pending` to `InFlight` transition with
a unique owner may dispatch. Release the mutation guard before network I/O.
Disable automatic retries, probes, redirects and alternate routes. Never reclaim
a dispatched slot. Replays receive a safe status only. An ambiguous dispatch
consumes the slot even if the provider never received it.

Recover incomplete creation and stale pending effects without sending, using a
conditional transition that excludes a competing claim. Expired in-flight calls
become `OutcomeUnknown` and retain the full allowance. Fence late responses.
Keep terminal receipts until usage is durably projected and no attempt can
reuse the slot. Cancellation, restart, suspend and restore never grant a new slot.
An unavailable advisor returns a bounded tool error. It cannot change a Task
outcome or satisfy a validation or publication gate.

Enforce serialized byte limits and a provider-enforced output cap that includes
reasoning. Offer a hard input, total-token or cost bound only on a route with a
proven request upper bound and, for money, worst-case pricing. Reject unsupported
hard limits. Keep estimates, unknown holds and measured usage distinct. Do not
claim a hard cap on the ACP executor or an entire workflow.

### Preserve accounting and isolation

Store only a bounded receipt with safe attribution and usage. Return advice
only to the live authorized caller. Exclude payloads from operational records,
tool previews and traces. Treat the executor's own history and possible echoes
as sensitive and require compatible retention policy. Follow [ADR 0011](0011-vendor-neutral-transaction-and-outbound-access.md),
[ADR 0041](0041-data-only-parked-turns.md), [ADR 0049](0049-agent-substrate-v1.md)
and [ADR 0058](0058-keyless-azure-openai-providers.md).

Project advisor usage once per physical request with a controller-assigned
inference role, distinct from review or repair. Include it once in Task totals.
Preserve gaps in executor coverage. [Usage observations](../../pkg/storage/v1/usage.go)
are cumulative measurements. They cannot grant spending authority.

## Consequences

The experiment can lose a useful answer after a crash. The trade buys a strict
limit on Orka dispatches without promising exactly-once billing. It adds a
bounded wait to a live prompt and load to the broker. Measure both before
expanding the pilot.

Native AI can later reach the same operation through a Task-authenticated
worker endpoint. Other ACP runtimes need explicit policy and lifecycle tests.
Multiple calls, child allowances or a shared monetary ceiling require conserved
reservations with [#159](https://github.com/orka-agents/orka/issues/159).
A rolling namespace quota is a separate scheduling decision. None of those
extensions is required to test whether advice pays for itself.
