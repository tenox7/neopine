#!/bin/sh
# Run by cclient.sh as user u.
cd "$HOME" && mkdir -p w/neo w/cc w/out
D=$HOME/w
fail=0
NEOPINE_TEST_CCLIENT=write NEOPINE_TEST_DIR=$D /t/local.test -test.run TestCClient -test.count=1 >w/write.out 2>&1 || { cat w/write.out; exit 1; }

echo "== c-client reads NeoPine's folders (want: one and three, not two; flags FA on three)"
for f in mbox mmdf mbx tenex mtx mx mix mh; do
	src=w/neo/$f
	if [ $f = mh ]; then printf 'Path: %s\n' "$D/neo" >.mh_profile; src="#mh/mh"; fi
	mailutil copy "$src" w/out/$f >/dev/null 2>w/out/$f.err
	# (the copy has c-client's own FOLDER INTERNAL DATA message too)
	got=$(grep -E '^Subject: (one|two|three)$' w/out/$f 2>/dev/null | tr '\n' ' ')
	flags=$(grep -A3 'Subject: three' w/out/$f 2>/dev/null | grep -c 'X-Status: FA')
	echo "$f: $got, flags on three: $flags $(tr '\n' ' ' <w/out/$f.err)"
	[ "$got" = "Subject: one Subject: three " ] || fail=1
	[ $f = mh ] || [ "$flags" = 1 ] || fail=1
done

echo "== c-client makes folders for NeoPine"
cat >w/seed <<'EOT'
From a@example.com Thu Dec 10 08:00:00 2026
From: a@example.com
Subject: one
Status: RO

Text one.

From a@example.com Thu Dec 10 08:01:00 2026
From: a@example.com
Subject: two
Status: RO
X-Status: D

Text two.

From a@example.com Thu Dec 10 08:02:00 2026
From: a@example.com
Subject: three
Status: RO
X-Status: FA

Text three.

EOT
printf 'Path: %s\n' "$D/cc" >.mh_profile
for f in mbox mmdf mbx tenex mtx mx mix mh; do
	dst="#driver.$f/w/cc/$f"
	[ $f = mbox ] && dst="#driver.unix/w/cc/$f"
	[ $f = mh ] && dst="#mh/mh"
	mailutil create "$dst" || echo "create $f failed"
	mailutil append w/seed "$dst" || echo "append to $f failed"
	# c-client removes "two" for good (expunge)
	name=w/cc/$f
	[ $f = mh ] && name="#mh/mh"
	mailutil prune "$name" "SUBJECT two" >/dev/null 2>&1 # its exit code is not 0 even when it works
done
ls -la w/cc

echo "== NeoPine reads them"
NEOPINE_TEST_CCLIENT=read NEOPINE_TEST_DIR=$D /t/local.test -test.run TestCClient -test.count=1 -test.v || fail=1
exit $fail
