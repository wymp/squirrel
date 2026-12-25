# Task summary

Top-level tasks only, in rough execution order. Check a box when the task's status is `Done`.

## Phase 001 - Foundations and spikes

* [x] [0001 - Initialize the repository](<./Phase 001/tasks/0001/task.md>)
* [ ] [0002 - Spike: setup network and captive portal](<./Phase 001/tasks/0002/task.md>)
* [ ] [0003 - Spike: choose the image builder](<./Phase 001/tasks/0003/task.md>)
* [ ] [0004 - Spike: relaying a target through the hub](<./Phase 001/tasks/0004/task.md>)
* [ ] [0005 - Spike: Syncthing's interface inside the dashboard](<./Phase 001/tasks/0005/task.md>)
* [ ] [0006 - Spike: public HTTPS on any port](<./Phase 001/tasks/0006/task.md>)
* [ ] [0007 - Manager project skeleton and a Pi 3 memory check](<./Phase 001/tasks/0007/task.md>)
* [ ] [0008 - Define the hardware support matrix and reference builds](<./Phase 001/tasks/0008/task.md>)

## Phase 002 - Base image and unit identity

* [ ] [0067 - Packages, the apt repository, and installing on an existing Raspberry Pi OS](<./Phase 002/tasks/0067/task.md>)
* [ ] [0009 - Build the squirrel image](<./Phase 002/tasks/0009/task.md>)
* [ ] [0066 - Unit key, provisioning tool and unit card](<./Phase 002/tasks/0066/task.md>)
* [ ] [0010 - Unit identity on first boot](<./Phase 002/tasks/0010/task.md>)
* [ ] [0011 - Configuration document and reconciler framework](<./Phase 002/tasks/0011/task.md>)
* [ ] [0012 - Privileged helper](<./Phase 002/tasks/0012/task.md>)
* [ ] [0013 - Baseline hardening](<./Phase 002/tasks/0013/task.md>)
* [ ] [0014 - Automatic updates for the OS, the bundled tools and squirrel](<./Phase 002/tasks/0014/task.md>)

## Phase 003 - Setup mode

* [ ] [0015 - Setup network and captive portal](<./Phase 003/tasks/0015/task.md>)
* [ ] [0016 - Setup wizard](<./Phase 003/tasks/0016/task.md>)
* [ ] [0017 - Leaving setup mode, with automatic fallback](<./Phase 003/tasks/0017/task.md>)
* [ ] [0018 - Recovery and factory reset](<./Phase 003/tasks/0018/task.md>)
* [ ] [0019 - Deliver the setup code and unit card to self-builders](<./Phase 003/tasks/0019/task.md>)

## Phase 004 - Storage

* [ ] [0020 - Prepare a new drive](<./Phase 004/tasks/0020/task.md>)
* [ ] [0021 - Adopt an existing drive](<./Phase 004/tasks/0021/task.md>)
* [ ] [0022 - Mount safety](<./Phase 004/tasks/0022/task.md>)
* [ ] [0023 - Drive encryption](<./Phase 004/tasks/0023/task.md>)
* [ ] [0058 - Add drives to the pool](<./Phase 004/tasks/0058/task.md>)
* [ ] [0024 - Storage status and time-to-full](<./Phase 004/tasks/0024/task.md>)
* [ ] [0025 - Replace or upgrade a drive, and move adopted data into the pool](<./Phase 004/tasks/0025/task.md>)

## Phase 005 - Hub

* [ ] [0026 - Public HTTPS and dynamic DNS](<./Phase 005/tasks/0026/task.md>)
* [ ] [0027 - Dashboard app and admin login](<./Phase 005/tasks/0027/task.md>)
* [ ] [0028 - Hub dashboard](<./Phase 005/tasks/0028/task.md>)
* [ ] [0029 - Syncthing on the hub](<./Phase 005/tasks/0029/task.md>)
* [ ] [0030 - Pairing helpers](<./Phase 005/tasks/0030/task.md>)

## Phase 006 - Backups

* [ ] [0031 - restic on the hub](<./Phase 006/tasks/0031/task.md>)
* [ ] [0032 - Backup sets](<./Phase 006/tasks/0032/task.md>)
* [ ] [0033 - Retention policies](<./Phase 006/tasks/0033/task.md>)
* [ ] [0034 - Backup safety guards](<./Phase 006/tasks/0034/task.md>)
* [ ] [0035 - Backup scheduler and runner](<./Phase 006/tasks/0035/task.md>)
* [ ] [0036 - Hub and target on one unit](<./Phase 006/tasks/0036/task.md>)
* [ ] [0037 - Restore](<./Phase 006/tasks/0037/task.md>)
* [ ] [0038 - Copies to a removable drive](<./Phase 006/tasks/0038/task.md>)
* [ ] [0063 - Offline copy from any computer](<./Phase 006/tasks/0063/task.md>)

## Phase 007 - Backup targets

* [ ] [0039 - Backup-target capability](<./Phase 007/tasks/0039/task.md>)
* [ ] [0040 - Pairing a hub with a target](<./Phase 007/tasks/0040/task.md>)
* [ ] [0041 - Relaying a target through the hub](<./Phase 007/tasks/0041/task.md>)
* [ ] [0042 - Repository maintenance on targets](<./Phase 007/tasks/0042/task.md>)
* [ ] [0043 - Manage targets from the hub](<./Phase 007/tasks/0043/task.md>)
* [ ] [0044 - Seed a target from an existing copy](<./Phase 007/tasks/0044/task.md>)
* [ ] [0061 - Back up restic clients to a target](<./Phase 007/tasks/0061/task.md>)

## Phase 008 - Operations

* [ ] [0045 - Notifications](<./Phase 008/tasks/0045/task.md>)
* [ ] [0046 - Configuration backup and unit replacement](<./Phase 008/tasks/0046/task.md>)
* [ ] [0047 - Passwords, secrets and the recovery kit](<./Phase 008/tasks/0047/task.md>)
* [ ] [0048 - Updates in the dashboard](<./Phase 008/tasks/0048/task.md>)
* [ ] [0064 - Metrics endpoint](<./Phase 008/tasks/0064/task.md>)

## Phase 009 - Migration support

* [ ] [0049 - Import an existing Syncthing identity](<./Phase 009/tasks/0049/task.md>)
* [ ] [0050 - Migration guide](<./Phase 009/tasks/0050/task.md>)

## Phase 010 - Productization

* [ ] [0051 - Reference builds and assembly guide](<./Phase 010/tasks/0051/task.md>)
* [ ] [0052 - Factory provisioning and unit labels](<./Phase 010/tasks/0052/task.md>)
* [ ] [0053 - User documentation](<./Phase 010/tasks/0053/task.md>)
* [ ] [0054 - Security review and threat model](<./Phase 010/tasks/0054/task.md>)
* [ ] [0055 - Release process and distribution](<./Phase 010/tasks/0055/task.md>)
* [ ] [0056 - Native support for more DNS providers](<./Phase 010/tasks/0056/task.md>)

## Backlog - Not yet scheduled

* [ ] [0057 - Apps alongside the hub](<./Backlog/tasks/0057/task.md>)
* [ ] [0059 - Hubs that can't forward a port](<./Backlog/tasks/0059/task.md>)
* [ ] [0060 - More than one dashboard user](<./Backlog/tasks/0060/task.md>)
* [ ] [0062 - A client helper for restic sources](<./Backlog/tasks/0062/task.md>)
* [ ] [0065 - Targets for more than one owner](<./Backlog/tasks/0065/task.md>)
