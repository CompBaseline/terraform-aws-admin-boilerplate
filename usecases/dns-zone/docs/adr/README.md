# Architecture Decision Records (dns-zone)

Design decisions that apply only to the `dns-zone` use case. Repository-wide ADRs are held by [`docs/adr/`](../../../../docs/adr/README.md), and placement and numbering follow [ADR-0001](../../../../docs/adr/0001-adr-process-and-placement.md).

## Index

### Placement

| ID | Title | Status |
| --- | --- | --- |
| [0001](0001-one-zone-per-environment-account.md) | Place one public zone in each environment's account, with prd as the apex | Accepted |

### Delegation and records

| ID | Title | Status |
| --- | --- | --- |
| [0002](0002-delegation-values-passed-by-input.md) | Receive the delegation NS and DS values as input, and let only the prd apply write them | Accepted |
| [0003](0003-records-written-by-target-owner.md) | The use case that owns a record's target writes the record | Accepted |

### Zone protection

| ID | Title | Status |
| --- | --- | --- |
| [0004](0004-zone-replacement-and-deletion-stopped.md) | Stop zone replacement and deletion, and fix force_destroy and accelerated recovery to false | Accepted |

### Observation and signing in us-east-1

| ID | Title | Status |
| --- | --- | --- |
| [0005](0005-query-logging-in-us-east-1.md) | Send public DNS query logs to a Log Group in us-east-1 encrypted with this use case's key | Accepted |
| [0006](0006-dnssec-with-own-key.md) | Enable DNSSEC with this use case's asymmetric key, and place two alarms | Accepted |
| [0007](0007-us-east-1-by-region-argument.md) | Place us-east-1 resources with the resource's region argument, not a provider alias | Accepted |
