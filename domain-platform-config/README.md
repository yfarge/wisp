# domain-platform-config

Finds, reads, splits and watches config.toml.

Owns finding, reading, splitting and watching `~/.config/wisp/config.toml`.
Each domain decodes its own section; this package does not interpret them.

## Dependency diagram

```mermaid
%%dep
graph TD
  subgraph " "
  config
  end
```
