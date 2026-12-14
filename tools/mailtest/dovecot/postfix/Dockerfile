# Postfix for the NeoPine test servers: takes mail for any address and
# gives it to Dovecot over LMTP. For tests only: it relays for anyone.
FROM debian:stable-slim
RUN apt-get update && DEBIAN_FRONTEND=noninteractive apt-get install -y --no-install-recommends postfix \
    && rm -rf /var/lib/apt/lists/*
COPY main.cf /etc/postfix/main.cf
EXPOSE 25
CMD ["postfix", "start-fg"]
