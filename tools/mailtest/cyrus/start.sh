# Cyrus logs only to syslog: a small syslogd sends it to the container log.
mkdir -p /run/cyrus/socket /run/cyrus/proc /run/cyrus/lock
chown -R cyrus:mail /run/cyrus
busybox syslogd -n -O /proc/self/fd/1 &
exec /usr/sbin/cyrmaster -C /etc/imapd.conf -M /etc/cyrus.conf
