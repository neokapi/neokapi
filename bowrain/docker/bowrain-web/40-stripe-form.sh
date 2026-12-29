#!/bin/sh
# Lets the web app load Stripe's payment form when STRIPE_PUBLISHABLE_KEY or
# STRIPE_SANDBOX_PUBLISHABLE_KEY has a publishable key. bowrain-server has settings of
# the same names, and the app loads the form only when one of them is set. nginx's
# entrypoint runs this script before nginx starts.
set -eu

conf=/etc/nginx/conf.d/stripe.conf
case " ${STRIPE_PUBLISHABLE_KEY:-} ${STRIPE_SANDBOX_PUBLISHABLE_KEY:-}" in
*" pk_"*) form=1 ;;
*) form=0 ;;
esac

changed=$(sed "s/^\(map \"\" \$stripe_form { default \)[01];/\1$form;/" "$conf")
if [ "$changed" = "$(cat "$conf")" ]; then
    exit 0
fi
# Without the change, the policy has no host of Stripe and the rest of the app works.
if ! { printf '%s\n' "$changed" >"$conf"; } 2>/dev/null; then
    echo "$0: cannot write $conf, so the payment form does not load"
fi
