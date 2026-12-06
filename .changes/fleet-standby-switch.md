---
bump: minor
---

`fleet.Service.SetUnitStandby` switches a unit's standby at runtime, either way, until it is switched again or the api restarts: switched on, the fleet keeps the unit running whenever no other work needs its GPU memory; switched off, it parks after its idle time. Needs rootpuller-api with `SetUnitStandby`. `rootpullertest.Fleet` answers it (`StandbyFunc`). `docs/fleet.md` now describes standby.
