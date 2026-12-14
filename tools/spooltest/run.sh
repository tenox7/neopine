#!/bin/sh
# Runs TestLiveSpool as user u on /var/mail/u in Debian (make spooltest).
set -e
apt-get update -qq >/dev/null && apt-get install -y -qq liblockfile-bin >/dev/null
useradd -m u
chown root:mail /var/mail && chmod 2775 /var/mail
touch /var/mail/u && chown u:mail /var/mail/u && chmod 660 /var/mail/u
before=$(stat -c '%i %U:%G %a' /var/mail/u)
su u -c "env HOME=/home/u SPOOL=/var/mail/u NEOPINE_TEST_SPOOL=/var/mail/u NEOPINE_TEST_N=${N:-150} \
	NEOPINE_TEST_DELIVER='sh /t/deliver.sh' /t/mbox.test -test.run TestLiveSpool -test.v -test.count=1"
after=$(stat -c '%i %U:%G %a' /var/mail/u)
echo "spool before: $before, after: $after"
[ "$before" = "$after" ] || { echo "FAIL: the spool file changed owner, mode or inode"; exit 1; }
ls /var/mail
