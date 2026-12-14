# maddy (foxcpp/maddy), an all-in-one mail server in Go: IMAP, SMTP and
# submission in one program. Mail is kept in SQLite.
FROM foxcpp/maddy:0.9.8
COPY maddy.conf /etc/maddy/maddy.conf

# Self-signed certificate (openssl only for this step).
RUN apk add --no-cache openssl && mkdir -p /etc/maddy/tls /var/lib/maddy /run/maddy \
    && openssl req -x509 -newkey rsa:2048 -nodes -days 3650 -subj /CN=mail.neopine.example \
       -keyout /etc/maddy/tls/key.pem -out /etc/maddy/tls/cert.pem \
    && apk del openssl

# Users. imap-acct create also makes Sent, Trash, Junk, Drafts and Archive,
# with SPECIAL-USE flags.
RUN for u in you friend; do \
      maddy --config /etc/maddy/maddy.conf creds create -p neopine $u@neopine.example \
      && maddy --config /etc/maddy/maddy.conf imap-acct create $u@neopine.example; \
    done

ENTRYPOINT ["/bin/maddy", "--config", "/etc/maddy/maddy.conf"]
CMD ["run"]
