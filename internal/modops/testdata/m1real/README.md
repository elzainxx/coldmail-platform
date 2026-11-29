# What module 1 really answers

These files are the bodies module 1's OWN handlers wrote (control-plane/internal/operator at the commit the harness builds, over its in-memory store: the same handlers, the same registry of dials, the same
envelope), captured byte for byte by a throwaway test that is not part of any repository. They are the fixtures of `m1real_test.go`, so that the platform's decoder is tested against what module 1 sends and
not against what the platform expects it to send (the first run against the real module found the decoder refusing the whole dial list for one dial's `env`, `TM_NODE_*`).

- `config_list_env.json`: `GET /v1/admin/config` with no override: all 74 dials, every value type (number, string, boolean, null), the secrets (`secret` true, no value) and an enumerated dial with `allowed`.
- `config_list_overrides.json`: the same list with three overrides in force (`override` an object, `source` `override`).
- `config_get_*.json`: `GET /v1/admin/config/{key}` for a secret, the node family (`env` `TM_NODE_*`), an enumerated dial and an optional dial that is unset.
- `config_put_response.json`, `config_put_unchanged_response.json`, `config_clear_response.json`: the answers of the dial writes (`{config, operation}`).
- `nodes_list.json`, `node_get.json`, `node_get_unregistered.json`: a held node with a cap of its own and a re-audit pending, a drained node, a configured node module 1 has no row for.
- `node_*_response.json`: the answers of the node writes (`{node, operation}`).
- `audit_page1.json`, `audit_page2.json`: two pages of module 1's own audit (the first has `next_cursor`).
- `errors.json`: the refusals (status, `Retry-After`, body), each named for what was asked.

Not covered: a node row from a real database (here `registered_at` is null), a dial that module 1 adds later (the client must tolerate new members and refuses new types).
