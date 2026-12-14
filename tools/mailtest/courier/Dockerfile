# Courier-IMAP 5.2 and OpenSMTPD 7.6 (Debian 13 packages). One image, two
# containers (see compose.yml); they share the Maildirs in /var/mail/neopine.
# The Courier package makes a self-signed certificate (/etc/courier/imapd.pem).
FROM debian:13.8-slim
RUN apt-get update && DEBIAN_FRONTEND=noninteractive apt-get install -y --no-install-recommends \
        courier-imap courier-authlib-userdb opensmtpd openssl ca-certificates busybox \
    && rm -rf /var/lib/apt/lists/*

# All mail belongs to one user, vmail. Each address has its own Maildir with
# the special folders. Courier has no SPECIAL-USE: clients go by the names.
RUN groupadd -g 5000 vmail && useradd -u 5000 -g 5000 -d /var/mail/neopine -s /usr/sbin/nologin vmail \
    && for u in you friend; do \
        d=/var/mail/neopine/$u@neopine.example; mkdir -p $d; maildirmake $d/Maildir; \
        for f in Sent Drafts Trash Junk Archive; do \
            maildirmake -f $f $d/Maildir; echo INBOX.$f >> $d/Maildir/courierimapsubscribed; \
        done; \
    done \
    && chown -R vmail:vmail /var/mail/neopine

# Courier logins: userdb, login = full address, password neopine.
RUN for u in you friend; do \
        a=$u@neopine.example; \
        userdb $a set uid=5000 gid=5000 home=/var/mail/neopine/$a mail=/var/mail/neopine/$a/Maildir; \
        echo neopine | userdbpw -md5 | userdb $a set systempw; \
    done \
    && makeuserdb \
    && sed -i 's/^authmodulelist=.*/authmodulelist="authuserdb"/' /etc/courier/authdaemonrc
COPY imapd.local /tmp/imapd.local
RUN cat /tmp/imapd.local >> /etc/courier/imapd && rm /tmp/imapd.local

# OpenSMTPD logins (the same users) and certificate.
RUN mkdir -p /etc/smtpd/tls \
    && for u in you friend; do echo "$u@neopine.example $(smtpctl encrypt neopine)"; done > /etc/smtpd/creds \
    && echo "@ vmail" > /etc/smtpd/vusers \
    && openssl req -x509 -newkey rsa:2048 -nodes -days 3650 -subj /CN=smtp.neopine.example \
        -keyout /etc/smtpd/tls/key.pem -out /etc/smtpd/tls/cert.pem 2>/dev/null \
    && chmod 600 /etc/smtpd/tls/key.pem
COPY smtpd.conf /etc/smtpd.conf
COPY start.sh /start.sh

EXPOSE 143 993 25 465 587
VOLUME /var/mail/neopine
CMD ["/bin/sh", "/start.sh"]
