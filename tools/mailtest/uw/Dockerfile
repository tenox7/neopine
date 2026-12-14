# UW IMAP (Pine's own server) and Exim on one box, as on a classic Unix host.
# Users are Unix accounts. INBOX is /var/mail/USER; folders are mbox files
# in the home directory, sub-folders are directories.

# Debian dropped the uw-imapd package after bullseye. Build imapd from
# Debian's uw-imap source (it has Debian's patches, OpenSSL 3 included).
FROM debian:bookworm-20261123-slim AS build
RUN sed -i 's/^Types: deb$/Types: deb deb-src/' /etc/apt/sources.list.d/debian.sources \
    && apt-get update && apt-get install -y --no-install-recommends \
       dpkg-dev gcc make libc6-dev libpam0g-dev libssl-dev
WORKDIR /src
# STARTTLS in c-client allows TLS 1.0 only; OpenSSL 3 and Go refuse that.
# The sed lets it use any TLS version, as port 993 does.
# ldb = Debian Linux with PAM. LOCKPGM: where Debian's mlock is.
RUN apt-get source uw-imap=8:2007f~dfsg-7 && cd uw-imap-2007f~dfsg \
    && sed -i 's/TLSv1_server_method ()/SSLv23_server_method ()/' src/osdep/unix/ssl_unix.c \
    && touch ip6 \
    && make ldb EXTRAAUTHENTICATORS= LOCKPGM=/usr/bin/mlock \
       EXTRACFLAGS='-Wno-parentheses -Wno-strict-aliasing' \
    && install -m 755 imapd/imapd /usr/sbin/imapd

FROM debian:bookworm-20261123-slim
# exim4-daemon-light: SMTP; openbsd-inetd: starts imapd for each connection;
# busybox: its syslogd prints the logs;
# mlock: lets imapd make dot-locks in /var/mail.
RUN apt-get update && DEBIAN_FRONTEND=noninteractive apt-get install -y --no-install-recommends \
       exim4-daemon-light openbsd-inetd busybox mlock netbase libpam-modules libssl3 openssl \
    && rm -rf /var/lib/apt/lists/*
COPY --from=build /usr/sbin/imapd /usr/sbin/imapd

# Self-signed certificate for imapd and Exim.
RUN openssl req -x509 -newkey rsa:2048 -nodes -days 3650 -subj /CN=mail.neopine.example \
       -keyout /etc/ssl/private/imapd.pem -out /etc/ssl/certs/imapd.pem \
    && cp /etc/ssl/certs/imapd.pem /etc/exim4/exim.crt \
    && cp /etc/ssl/private/imapd.pem /etc/exim4/exim.key \
    && chown root:Debian-exim /etc/exim4/exim.key && chmod 640 /etc/exim4/exim.key

# Users: new homes get only the special folders (empty files are empty mbox
# folders). Exim reads /etc/shadow to check SMTP logins.
RUN mkdir /etc/skel-mail && cd /etc/skel-mail && touch Sent Drafts Trash Junk Archive && chmod 600 * \
    && for u in you friend; do \
         useradd -m -k /etc/skel-mail -s /bin/sh $u && echo $u:neopine | chpasswd \
         && install -m 660 -o $u -g mail /dev/null /var/mail/$u; \
       done \
    && adduser Debian-exim shadow

COPY inetd.conf /etc/inetd.conf
COPY c-client.cf /etc/c-client.cf
COPY exim4.conf /etc/exim4/exim4.conf
COPY start.sh /start.sh
EXPOSE 25 143 465 587 993
CMD ["sh", "/start.sh"]
