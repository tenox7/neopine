#!/bin/sh
# Starts Stalwart. At the first start it runs once in recovery mode (no mail
# services, only the management API on 127.0.0.1:8080) and loads setup.json
# through JMAP: the domain, the users, the listeners (also 143 and 587), the
# special folders, the log on the console, and no spam filter (it put test
# mail from port 25 into Junk). Then it starts normally.
set -e
cfg=/etc/stalwart/config.json
api=http://127.0.0.1:8080
admin=admin:neopine-setup # recovery admin, for the setup run only

jmap() {
	curl -sf -u $admin -H 'Content-Type: application/json' $api/jmap/ \
		-d "{\"using\":[\"urn:ietf:params:jmap:core\",\"urn:stalwart:jmap\"],\"methodCalls\":$1}"
}
# Stop if Stalwart refused any part.
check() {
	case "$1" in
	*notCreated* | *notUpdated* | *'["error"'*)
		echo "neopine: setup failed: $1"
		exit 1
		;;
	esac
}

if [ ! -f /var/lib/stalwart/neopine-setup ]; then
	STALWART_RECOVERY_MODE=1 STALWART_RECOVERY_MODE_BIND=127.0.0.1 \
		STALWART_RECOVERY_ADMIN=$admin stalwart --config $cfg &
	pid=$!
	until curl -sf -u $admin $api/jmap/session >/dev/null; do sleep 0.5; done
	# Allow the short test password. The new rule counts after a reload.
	r=$(jmap '[["x:Authentication/set",{"update":{"singleton":{"minPasswordLength":1,"minPasswordStrength":"zero"}}},"a"],
		["x:Action/set",{"create":{"r":{"@type":"ReloadSettings"}}},"b"]]')
	check "$r"
	r=$(jmap "$(cat /setup.json)")
	check "$r"
	kill $pid
	wait $pid || true
	touch /var/lib/stalwart/neopine-setup
fi

rm -f /tmp/neopine-ready
stalwart --config $cfg &
pid=$!
trap 'kill -TERM $pid; wait $pid' TERM INT
until curl -sf $api/healthz/live >/dev/null; do sleep 0.5; done
touch /tmp/neopine-ready
echo "neopine: users you@ and friend@neopine.example are ready"
wait $pid
