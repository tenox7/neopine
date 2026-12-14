#!/bin/sh
# A mail server: deliver NEOPINE_TEST_N messages to $SPOOL under a dot-lock,
# as Debian's mail programs do. Used by make spooltest.
i=1
while [ "$i" -le "$NEOPINE_TEST_N" ]; do
	dotlockfile -l -r 50 "$SPOOL.lock" || exit 1
	printf 'From mta@example.com %s\nFrom: mta@example.com\nSubject: live %d\n\nbody %d\nFrom me, a line\n\n' \
		"$(LC_ALL=C date '+%a %b %e %H:%M:%S %Y')" "$i" "$i" >>"$SPOOL"
	dotlockfile -u "$SPOOL.lock"
	i=$((i + 1))
done
