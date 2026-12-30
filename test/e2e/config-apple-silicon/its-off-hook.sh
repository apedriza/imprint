#!/bin/sh
# Copyright The Imprint Authors.
# SPDX-License-Identifier: Apache-2.0
#
# Test-only KubeVirt onDefineDomain hook for Apple silicon: turns off the GIC ITS, because guests
# hang on lost MSIs under nested KVM. Never needed on real hardware.
while [ $# -gt 1 ]; do [ "$1" = --domain ] && D="$2"; shift; done
printf '%s' "$D" | sed 's#<domain type=\([^ >]*\)[^>]*>#<domain type=\1 xmlns:qemu="http://libvirt.org/schemas/domain/qemu/1.0">#; s#</domain>#<qemu:commandline><qemu:arg value="-machine"/><qemu:arg value="its=off"/></qemu:commandline></domain>#'
