# Changelog

## Unreleased

- `check`: find the planned SNCB/NMBS connection via iRail, merge iRail realtime with manual actuals, reroute missed transfers to the fastest catchable alternative, and evaluate compensation tracks per ticket type (JSON output).
- `claim`: turn a check result into My NMBS compensation form values (JSON or text); refuses below 60 minutes unless `--force`; never submits.
- Agent skill `skills/sncb-delay/SKILL.md`.
