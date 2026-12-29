#!/usr/bin/env bash
# test.sh [go test's arguments]: the tests under the race detector, as make test and
# CI run them. Every package by default.
#
# dax fsyncs what it records, some eighty times for a session of one answer, and
# the tests open thousands of sessions: half their time was the disk's. So their
# temporary files are in memory where Linux has a /dev/shm with 2 GiB free (a
# container's has 64 MiB; a run takes up to 900 MiB), and go's own with them,
# since GOTMPDIR, which would keep those on disk, moves t.TempDir too. The directory
# is the same each time, because go test answers from its cache only while TMPDIR is
# as it was: with that, what a change does not reach is not run again.
set -euo pipefail
shm=/dev/shm/dax-tests-$(id -u)
free=$(df -Pk /dev/shm 2>/dev/null | awk 'NR==2 {print $4}') || free=
if [ -z "${GOTMPDIR:-}" ] && [ "${free:-0}" -gt 2097152 ] && [ ! -L "$shm" ] && { mkdir -m 700 "$shm" 2>/dev/null || [ -O "$shm" ]; }; then
	# What a run that was killed left would be held in memory until a reboot. One
	# that cannot be removed stays.
	find "$shm" -mindepth 1 -maxdepth 1 -mmin +120 -exec rm -rf {} + 2>/dev/null || true
	export TMPDIR=$shm
fi
[ $# -gt 0 ] || set -- ./...
exec "${GO:-go}" test -race -timeout 30m "$@"
