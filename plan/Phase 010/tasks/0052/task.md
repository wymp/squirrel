# 0052 - Factory provisioning and unit labels

**Status:** Not started  
**Phase:** Phase 010 - Productization  
**Depends on:** [0066 - Unit key, provisioning tool and unit card](<../../../Phase 002/tasks/0066/task.md>), [0009 - Build the squirrel image](<../../../Phase 002/tasks/0009/task.md>)

## Goal
The process for making pre-made units in volume (S25).

## Steps
Flash the image, run `squirrel-provision` in batch mode on the SD card, print the unit card, burn-in test the
hardware (drive SMART, a sustained write, network), pack the card with the unit. No unit boots for its identity, and
the station keeps no secrets: at most a public record of unit IDs and Syncthing device IDs for support.

## Done when
A batch of units can be provisioned with a script and a label printer, and an audit of the station finds no unit
keys.
