# domain-platform-notification

Delivery.

Owns one consumer per channel (desktop now, phone later) of `notification.requested`.
It does not decide whether to notify; status does.

## Dependency diagram

```mermaid
%%dep
graph TD
  subgraph " "
  channel
  desktop --> channel
  end
```
