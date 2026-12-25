<!-- Preserved verbatim from the original README.md (last edited 2024-01-02) when the vision and plan were written on 2026-10-14. -->

Wymp Squirrel
=========================================================================================================

**Goal:** Create an easily replicable Raspberry Pi SD card image and provisioning software that together create a simple,
secure, mostly plug-and-play backup solution.

**Considerations:**

* Drive should be encrypted - password should be printed and packaged along with the syncthing ID
  * encryption password should also be the primary user password
* Should auto-update syncthing and ks-\* packages
* Should not risk keys falling out of date on apt repos
* Should periodically restart the machine
* Should allow for power-user configurability
* Should be able to update the underlying raspi image and migrate the syncthing data


### Process

1. Buy pi, chip and hard drive
2. Flash custom image to chip
3. Run utility to encrypt pi SD card (see below)
4. Plug in hard drive
5. Boot pi - see below for what happens on first boot
6. Run provisioning software (see below)


### TODO

1. Create custom Raspi image with the following characteristics:
   * Has primary `squirrel` user
   * Has firewall with only port 22 open
   * Starts syncthing on boot
   * Reads special instructions from `/home/squirrel/external/config.json` file if present:
     * Wifi SSID and password
     * New disk encryption password (if this is present, should run script to change password then delete from config. see [here](https://www.cyberciti.biz/security/how-to-change-luks-disk-encryption-passphrase-in-linux/))
       * Should first try to decrypt using password on disk; then try using the new password, just in case this is a new hard drive
     * (optional) Backup frequency (default: Sun,Wed)
     * (optional) Backup time (default: 3am)
   * Does the following on first boot:
     * Generates new hostname (`squirrel-[xxxxyyyy]`)
     * Generates login/encryption password for `squirrel` user
     * Changes `squirrel` password to the above
     * Clears and regenerates syncthing id
2. Create Pi external provisioning util
   * Should generate random password and encrypt root partition
   * Should store password in file on boot partition
3. Create provisioning software:
   * Should update image software
   * Should get encryption/login password used to decrypt SD card
   * Should identify external drive and encrypt it with encryption/login password (with confirmation)
   * Should create skeleton folder structure on hard drive and establish hard drive decrypt/mount on boot
   * Should set up new syncthing instance
   * Should output the following:
     * hostname
     * encryption/login password
     * syncthing device ID


### References

* https://rr-developer.github.io/LUKS-on-Raspberry-Pi/

