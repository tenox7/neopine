#!/bin/sh
# syslogd: imapd and Exim log to syslog; this prints it to the container log.
busybox syslogd -n -O - &
# Exim: the SMTP daemon; it runs its queue every 5 minutes.
exim4 -bd -q5m
# inetd: starts one imapd for each IMAP connection. -i: stay in the foreground.
exec inetd -i
