# 0026 - Public HTTPS and dynamic DNS

**Status:** Not started  
**Phase:** Phase 005 - Hub  
**Depends on:** [0006 - Spike: public HTTPS on any port](<../../../Phase 001/tasks/0006/task.md>), [0011 - Configuration document and reconciler framework](<../../../Phase 002/tasks/0011/task.md>)

## Goal
Implement S09 from [0006 - Spike: public HTTPS on any port](<../../../Phase 001/tasks/0006/task.md>): a trusted certificate for the hub's public name on any forwarded port, and a name that
follows the home IP.

## Done when
A new hub set up with a DuckDNS name, and another with an own domain through CNAME delegation, are both reachable over
HTTPS on non-standard external ports, and renewals work.

## From spike 0006
Use the spike's findings ([result](<../../../Phase 001/tasks/0006/RESULT.md>)): Caddy's `dynamic_dns` app, alerts on
failing renewals, the LAN address beside the public one, the CT-log note in the owner docs, and a live test of the
own-domain CNAME path.
