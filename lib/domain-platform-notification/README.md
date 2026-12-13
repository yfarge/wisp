# domain-platform-notification

Delivery.

Owns one consumer per channel (desktop now, phone later) of `notification.requested`.
It does not decide whether to notify; status does.

`channel.Request` records `notification.requested`, the note as its payload, keyed by the note's pane, in the caller's transaction; `channel.NoteOf` reads the note back.
Each channel consumes the event in wispd. The `desktop` consumer posts each note through `gateway/notify`, with no transaction open (`Deliver`), and skips one more than `notify.Late` (30 s) old, which you'd get long after the fact.
Delivery is best effort: a note that can't be posted is logged, once until a post goes through, and never fails the consumer, so it holds up no later note.

## Dependency diagram

```mermaid
%%dep
graph TD
  subgraph " "
  channel
  desktop --> channel
  end
```
