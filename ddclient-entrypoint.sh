#!/bin/sh
set -e

# Generate ddclient configuration based on provider
CONF_FILE="/etc/ddclient/ddclient.conf"

# Check if DDNS is enabled
if [ "${DDNS_ENABLED}" != "true" ]; then
    echo "DDNS is disabled (DDNS_ENABLED != true). Exiting."
    exit 0
fi

# Check required variables
if [ -z "${DDNS_PROVIDER}" ]; then
    echo "Error: DDNS_PROVIDER environment variable is required"
    echo "Supported providers: duckdns, cloudflare, he, noip, dyndns, namecheap"
    exit 1
fi

echo "Configuring DDClient for provider: ${DDNS_PROVIDER}"

# Generate configuration based on provider
case "${DDNS_PROVIDER}" in
    duckdns)
        if [ -z "${DDNS_TOKEN}" ] || [ -z "${DDNS_HOSTNAME}" ]; then
            echo "Error: DDNS_TOKEN and DDNS_HOSTNAME are required for DuckDNS"
            exit 1
        fi
        cat > ${CONF_FILE} << EOF
daemon=300
syslog=yes
pid=/var/run/ddclient.pid
ssl=yes
use=web
web=checkipv6.dyndns.com
web-skip='IP Address'

protocol=duckdns
server=www.duckdns.org
login=nouser
password=${DDNS_TOKEN}
${DDNS_HOSTNAME}.duckdns.org
EOF
        ;;

    cloudflare)
        if [ -z "${DDNS_TOKEN}" ] || [ -z "${DDNS_HOSTNAME}" ] || [ -z "${DDNS_ZONE}" ]; then
            echo "Error: DDNS_TOKEN, DDNS_HOSTNAME, and DDNS_ZONE are required for Cloudflare"
            exit 1
        fi
        cat > ${CONF_FILE} << EOF
daemon=300
syslog=yes
pid=/var/run/ddclient.pid
ssl=yes
use=web
web=checkipv6.dyndns.com
web-skip='IP Address'

protocol=cloudflare
zone=${DDNS_ZONE}
login=token
password=${DDNS_TOKEN}
${DDNS_HOSTNAME}
EOF
        ;;

    he)
        if [ -z "${DDNS_TOKEN}" ] || [ -z "${DDNS_HOSTNAME}" ]; then
            echo "Error: DDNS_TOKEN and DDNS_HOSTNAME are required for Hurricane Electric"
            exit 1
        fi
        cat > ${CONF_FILE} << EOF
daemon=300
syslog=yes
pid=/var/run/ddclient.pid
ssl=yes
use=web
web=checkipv6.dyndns.com
web-skip='IP Address'

protocol=dyndns2
server=dyn.dns.he.net
login=${DDNS_HOSTNAME}
password=${DDNS_TOKEN}
${DDNS_HOSTNAME}
EOF
        ;;

    noip)
        if [ -z "${DDNS_USERNAME}" ] || [ -z "${DDNS_PASSWORD}" ] || [ -z "${DDNS_HOSTNAME}" ]; then
            echo "Error: DDNS_USERNAME, DDNS_PASSWORD, and DDNS_HOSTNAME are required for No-IP"
            exit 1
        fi
        cat > ${CONF_FILE} << EOF
daemon=300
syslog=yes
pid=/var/run/ddclient.pid
ssl=yes
use=web
web=checkipv6.dyndns.com
web-skip='IP Address'

protocol=noip
server=dynupdate.no-ip.com
login=${DDNS_USERNAME}
password=${DDNS_PASSWORD}
${DDNS_HOSTNAME}
EOF
        ;;

    dyndns)
        if [ -z "${DDNS_USERNAME}" ] || [ -z "${DDNS_PASSWORD}" ] || [ -z "${DDNS_HOSTNAME}" ]; then
            echo "Error: DDNS_USERNAME, DDNS_PASSWORD, and DDNS_HOSTNAME are required for DynDNS"
            exit 1
        fi
        cat > ${CONF_FILE} << EOF
daemon=300
syslog=yes
pid=/var/run/ddclient.pid
ssl=yes
use=web
web=checkipv6.dyndns.com
web-skip='IP Address'

protocol=dyndns2
server=members.dyndns.org
login=${DDNS_USERNAME}
password=${DDNS_PASSWORD}
${DDNS_HOSTNAME}
EOF
        ;;

    namecheap)
        if [ -z "${DDNS_PASSWORD}" ] || [ -z "${DDNS_HOSTNAME}" ] || [ -z "${DDNS_DOMAIN}" ]; then
            echo "Error: DDNS_PASSWORD, DDNS_HOSTNAME, and DDNS_DOMAIN are required for Namecheap"
            exit 1
        fi
        cat > ${CONF_FILE} << EOF
daemon=300
syslog=yes
pid=/var/run/ddclient.pid
ssl=yes
use=web
web=checkipv6.dyndns.com
web-skip='IP Address'

protocol=namecheap
server=dynamicdns.park-your-domain.com
login=${DDNS_DOMAIN}
password=${DDNS_PASSWORD}
${DDNS_HOSTNAME}
EOF
        ;;

    *)
        echo "Error: Unsupported DDNS provider: ${DDNS_PROVIDER}"
        echo "Supported providers: duckdns, cloudflare, he, noip, dyndns, namecheap"
        exit 1
        ;;
esac

echo "DDClient configuration generated successfully"
echo "Starting DDClient..."

# Run ddclient
exec ddclient -daemon=300 -foreground -verbose -debug
