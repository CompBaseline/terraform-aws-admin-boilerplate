# Architecture Decision Records (ops-notification)

Design decisions that apply only to the `ops-notification` use case. The repository-wide ADRs are held by [`docs/adr/`](../../../../docs/adr/README.md), and placement and numbering follow [ADR-0001](../../../../docs/adr/0001-adr-process-and-placement.md).

## Index

### Placement

| ID | Title | Status |
| --- | --- | --- |
| [0001](0001-topic-per-account-in-workload-root.md) | Place the notification Topic in each account's workload root, place the us-east-1 Topic only in accounts that hold us-east-1 alarms, and do not send across accounts | Accepted |

### Publishers and liveness

What reaches the Topic (publishers) and whether the delivery path is working (heartbeat) are placed in one group as decisions about the Topic's entry.

| ID | Title | Status |
| --- | --- | --- |
| [0002](0002-fixed-publishers.md) | Fix the Topic's publishers to budgets, cloudwatch, costalerts and events (cloudwatch for the us-east-1 Topic), and do not make them an input | Accepted |
| [0003](0003-daily-heartbeat.md) | A human watches the liveness of the notification path through a daily heartbeat at 09:00 (Asia/Tokyo) | Accepted |

### Destination

| ID | Title | Status |
| --- | --- | --- |
| [0004](0004-chat-destination-read-only.md) | Make the notification destination a Chatbot Slack channel, and narrow the guardrail and the channel role with the same read policy | Accepted |
