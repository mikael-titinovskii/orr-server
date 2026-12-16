# TODO

Outstanding work, kept short. Each item names what "done" looks like so it can
be closed without re-litigating the scope.

## Deployment

- [ ] **Run more than one replica.**
  `orr serve` keeps routing state and the stats rings in memory and elects one
  writer through `leader_lease`, but the release stays at `replicas: 1`
  (`platform.yaml`) because a rollout with `maxUnavailable` rounded down to 0
  would stall: a standby pod never reports Ready, so the old pod is never
  removed.
  *Done when* the chart's service schema accepts
  `strategy.rollingUpdate.maxUnavailable`, `platform.yaml` sets
  `replicas: 2` and `readinessProbe.path: /ready`, and a rolling release leaves
  no failed requests. See `docs/deployment.md` § One writer.
