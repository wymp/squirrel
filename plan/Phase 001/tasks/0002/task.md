# 0002 - Spike: setup network and captive portal

**Status:** Not started  
**Phase:** Phase 001 - Foundations and spikes

## Goal
Prove the setup flow's first steps on real hardware (S15): the unit broadcasts `squirrel-xxxxxxxx`, a phone joins
with the setup code, and the wizard opens automatically.

## Questions to answer
- Can NetworkManager run the access point (WPA2) on a Pi 3 B/B+, 4 and 5, and how reliable is it?
- Does a dnsmasq catch-all DNS answer trigger the captive-portal sheet on current iOS and Android? Which detection
  URLs need special handling?
- How fast and reliable is switching from access point to client mode? Can a failed join fall back to setup mode
  cleanly (S15)?

## Done when
A written result (in this task's folder) with working configuration snippets, tested on at least a Pi 3 and a Pi 4,
with an iPhone and an Android phone.
