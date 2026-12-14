#!/bin/bash
# Starts Apache James and makes the NeoPine test users through WebAdmin.
set -e
cd /root

# A self-signed certificate. The password is the one in James's default config.
if [ ! -f conf/keystore ]; then
	keytool -genkeypair -alias james -keyalg RSA -keysize 2048 -validity 3650 \
		-dname CN=localhost -storetype PKCS12 -keystore conf/keystore \
		-storepass james72laBalle -keypass james72laBalle
fi

# James, as the image starts it.
rm -f /tmp/neopine-ready
java -Dlogback.configurationFile=/root/conf/logback.xml -Dworking.directory=/root/ \
	-Djdk.tls.ephemeralDHKeySize=2048 -Dextra.props=/root/conf/jvm.properties \
	-cp @/root/jib-classpath-file org.apache.james.MemoryJamesServerMain &
pid=$!
trap 'kill -TERM $pid; wait $pid' TERM INT

# Wait for WebAdmin, then make the domain and the users (again after a restart:
# the memory image keeps nothing).
api=http://127.0.0.1:8000
until curl -sf $api/healthcheck >/dev/null; do sleep 1; done
curl -sf -X PUT $api/domains/neopine.example
for u in you friend; do
	curl -sf -X PUT $api/users/$u@neopine.example -H 'Content-Type: application/json' -d '{"password":"neopine"}'
done
touch /tmp/neopine-ready
echo "neopine: users you@ and friend@neopine.example are ready"
wait $pid
