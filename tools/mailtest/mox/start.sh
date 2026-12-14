#!/bin/sh
# Starts mox localserve and adds the NeoPine test users at the first start.
# localserve is mox's test mode: self-signed TLS, ports = normal port + 1000,
# and the queue gives all mail to this same server (nothing goes out).
set -e
D=/data/mox
C="mox -config $D/mox.conf"

# First start: write the config. 0.0.0.0, so Docker can forward the ports.
if [ ! -f $D/mox.conf ]; then
	mox localserve -dir $D -ip 0.0.0.0 -initonly
	# Less log: no full protocol traces.
	sed -i 's/^LogLevel: .*/LogLevel: info/' $D/mox.conf
fi

rm -f $D/ctl $D/neopine-ready
mox localserve -dir $D &
pid=$!
trap 'kill -TERM $pid; wait $pid' TERM INT

# Wait for the control socket, then add the domain and the users once.
while [ ! -S $D/ctl ]; do sleep 0.2; done
if [ ! -f $D/neopine-users ]; then
	$C config domain add neopine.example you you
	$C config account add friend friend@neopine.example
	echo neopine1 | $C setaccountpassword you >/dev/null
	echo neopine1 | $C setaccountpassword friend >/dev/null
	# No 15 s wait for mail from new senders, and no junk filter (it rejects
	# test mail on port 37025). mox reloads domains.conf itself.
	sed -i -e 's/NoCustomPassword: true/NoFirstTimeSenderDelay: true/' \
		-e '/^[[:space:]]*JunkFilter:$/,/^[[:space:]]*RareWords:/d' $D/domains.conf
	touch $D/neopine-users
fi
touch $D/neopine-ready
echo "neopine: users you@ and friend@neopine.example are ready"
wait $pid
