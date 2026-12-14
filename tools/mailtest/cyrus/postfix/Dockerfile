# Postfix for the Cyrus test server. Port 25 takes mail for any address
# without a login; 587 (STARTTLS) and 465 (TLS) need a login.
# All mail goes to Cyrus over LMTP. For tests only.
FROM debian:13.8-slim
RUN apt-get update && DEBIAN_FRONTEND=noninteractive apt-get install -y --no-install-recommends \
        postfix sasl2-bin libsasl2-modules openssl \
    && rm -rf /var/lib/apt/lists/*
# The test users, password neopine (the same as in Cyrus).
RUN for u in you friend; do echo neopine | saslpasswd2 -p -c -u neopine.example $u; done \
    && chown root:sasl /etc/sasldb2 && chmod 640 /etc/sasldb2 && adduser postfix sasl
RUN mkdir -p /etc/postfix/tls \
    && openssl req -x509 -newkey rsa:2048 -nodes -days 3650 -subj /CN=smtp.neopine.example \
        -keyout /etc/postfix/tls/key.pem -out /etc/postfix/tls/cert.pem 2>/dev/null
COPY main.cf /etc/postfix/main.cf
COPY smtpd.conf /etc/postfix/sasl/smtpd.conf
# No chroot (smtpd must read /etc/sasldb2). Submission ports need a login.
RUN postconf -F '*/*/chroot = n' \
    && postconf -M 'submission/inet=submission inet n - n - - smtpd -o smtpd_tls_security_level=encrypt -o smtpd_sasl_auth_enable=yes -o smtpd_relay_restrictions=permit_sasl_authenticated,reject -o smtpd_recipient_restrictions=permit_sasl_authenticated,reject' \
    && postconf -M 'submissions/inet=submissions inet n - n - - smtpd -o smtpd_tls_wrappermode=yes -o smtpd_sasl_auth_enable=yes -o smtpd_relay_restrictions=permit_sasl_authenticated,reject -o smtpd_recipient_restrictions=permit_sasl_authenticated,reject'
EXPOSE 25 465 587
CMD ["postfix", "start-fg"]
