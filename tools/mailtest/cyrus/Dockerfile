# Cyrus IMAP 3.10 (Debian 13 package), the server Fastmail uses.
# Users come from sasldb. A self-signed certificate is made here.
FROM debian:13.8-slim
RUN apt-get update && DEBIAN_FRONTEND=noninteractive apt-get install -y --no-install-recommends \
        cyrus-imapd sasl2-bin libsasl2-modules openssl busybox \
    && rm -rf /var/lib/apt/lists/* /var/lib/cyrus/master.pid
# The test users, password neopine.
RUN for u in you friend; do echo neopine | saslpasswd2 -p -c -u neopine.example $u; done \
    && chown root:sasl /etc/sasldb2 && chmod 640 /etc/sasldb2
RUN mkdir -p /etc/cyrus-tls \
    && openssl req -x509 -newkey rsa:2048 -nodes -days 3650 -subj /CN=imap.neopine.example \
        -keyout /etc/cyrus-tls/key.pem -out /etc/cyrus-tls/cert.pem 2>/dev/null \
    && chown -R cyrus:mail /etc/cyrus-tls
COPY imapd.conf cyrus.conf /etc/
COPY start.sh /start.sh
EXPOSE 143 993 24
CMD ["/bin/sh", "/start.sh"]
