# Courier-IMAP: IMAP with STARTTLS on 143, IMAPS on 993.
# Courier logs only to syslog: a small syslogd sends it to the container log.
busybox syslogd -n -O /proc/self/fd/1 &
sleep 1
# The run folders (systemd-tmpfiles makes them on a normal system).
install -d -m 775 -g courier /run/courier
install -d -m 750 -o courier -g courier /run/courier/authdaemon
/usr/sbin/authdaemond start
/usr/lib/courier/imapd start
/usr/lib/courier/imapd-ssl start
wait
