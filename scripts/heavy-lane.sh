# Sourced first by each script that boots a simulator, builds, archives or
# installs the iOS app, or runs a daemon fixture, and by the menu bar
# shots:
#
#	. "$(dirname "$0")/../../../scripts/heavy-lane.sh"
#
# The script takes the heavy lane; one that sets slot_lane=light before it
# takes the light lane. Run outside that lane, the script runs itself again
# in it through the slot helper (built first, cached), with the same
# arguments, and its exit status passes through. bin/heavyslot sets
# HEAVYSLOT_LANE for the command it runs, so the script under `make
# ios-shots` (or run again here) goes on at once instead of waiting for its
# own slot; a light script in the heavy lane goes on too. The hold's bound
# is slot_max_hold (default 30m): past it the helper ends the script's
# process group. URGENT=1 queues it ahead. HEAVY_CHECK_PARALLEL=1 runs it
# without a slot.
slot_lane=${slot_lane:-heavy}
case ${HEAVYSLOT_LANE:-}:${HEAVY_CHECK_PARALLEL:-} in
heavy:* | "$slot_lane":* | *:1) ;;
*)
	heavy_lane_root=$(cd "$(dirname "$0")" && git rev-parse --show-toplevel) || exit 1
	(cd "$heavy_lane_root" && GO="${GO:-go}" scripts/go-check.sh build -o bin/heavyslot ./scripts/heavyslot) || exit 1
	heavy_lane_urgent=
	[ "${URGENT:-}" != 1 ] || heavy_lane_urgent=-urgent
	exec "$heavy_lane_root/bin/heavyslot" -target "$(basename "$0")" -lane "$slot_lane" \
		-max-hold "${slot_max_hold:-30m}" $heavy_lane_urgent -- sh "$0" "$@"
	;;
esac
