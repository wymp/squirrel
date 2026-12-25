#!/bin/bash

##
#
# This script is intended to be run on a fresh raspberry pi installation with a target backup hard drive inserted. It
# sets the machine up with the necessary software, encryption and keys to run the backup system.
#
# Steps:
#
# 1. Use apt to install syncthing
#
##

##
# References:
#
# * Full disk encryption:
#   * https://rr-developer.github.io/LUKS-on-Raspberry-Pi/
#   * https://github.com/ViRb3/pi-encrypted-boot-ssh
# * Mounting loopback devices: https://askubuntu.com/questions/69363/mount-single-partition-from-image-of-entire-disk-device
##

##
# Notes:
#
# * Installed virtualbox for easy raspberry pi interactions
##
