# domain-platform-notification

Delivery.

Owns one consumer per channel (desktop now, phone later) of `notification.requested`.
It does not decide whether to notify; status does.

`channel.Requests.Request` is `notification.requested`. Until the daemon exists it is a call:
it delivers to each channel in turn and joins their errors. After the daemon it is an event:
it writes the event, and each channel consumes it.
The `desktop` channel delivers through `gateway/notify`.

## Dependency diagram

```mermaid
%%dep
graph TD
  subgraph " "
  channel
  desktop --> channel
  end
```
