## Summary

- Behavior changed and user task served:
- Defect prevented or problem solved:
- Affected consumers (CLI, daemon, TUI, Web UI, Gio desktop, Starlark, Cloudflare relay):

## Contract updates

- Specification or decision docs updated under [docs/README.md](../docs/README.md) (or `N/A` with reason):

## Verification

List commands run and their results. Separate local checks from live-provider, reboot, desktop-app, and cloud-service checks.

- [ ] `just verify` (or list exact Go, web, docs, and Cloudflare checks run)
- [ ] New tests verified against a mutation probe (reverted before commit)

## Checklist

- [ ] Single concern per commit using global git identity and no agent trailers
- [ ] Follows [CONTRIBUTE.md](../CONTRIBUTE.md) (no prose comments in source, no non-Go directive comments, no compatibility shims)
- [ ] Preserves authority boundaries in [REVIEW.md](../REVIEW.md) (journal integrity, recovery, protocol schema, approval order, secret masking, and sandbox honesty)
