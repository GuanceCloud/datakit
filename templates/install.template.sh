# dk_upgrader: supports mirror query parameters
# DataKit install script for UNIX-like OS
# Wed Aug 11 11:35:28 CST 2021
# Author: tanb@jiagouyun.com

# https://stackoverflow.com/questions/19339248/append-line-to-etc-hosts-file-with-shell-script/37824076
# usage: updateHosts ip domain1 domain2 domain3 ...
updateHosts() {
	for n in "$@"
	do
		if [ "$n" != "$1" ]; then
			# echo $n
			ip_address=$1
			host_name=$n
			# find existing instances in the host file and save the line numbers
			matches_in_hosts="$(grep -n "$host_name" /etc/hosts | cut -f1 -d:)"
			host_entry="${ip_address} ${host_name}"

			if [ -n "$matches_in_hosts" ]
			then
				# iterate over the line numbers on which matches were found
				for line_number in $matches_in_hosts; do
					# replace the text of each line with the desired host entry
					if [[ "$OSTYPE" == "darwin"* ]]; then
						$sudo_cmd sed -i '' "${line_number}s/.*/${host_entry} /" /etc/hosts
					else
						$sudo_cmd sed -i "${line_number}s/.*/${host_entry} /" /etc/hosts
					fi
				done
			else
				echo "$host_entry" | $sudo_cmd tee -a /etc/hosts > /dev/null
			fi
		fi
	done
}

set -e


# Verify the installer before granting it execution privileges. This script
# itself must come from a trusted bootstrap channel.
verify_installer() {
	local artifact_url="$1" artifact_file="$2" url_suffix="${3-}"
	local artifact_manifest="${artifact_file}.manifest"
	local artifact_signature="${artifact_file}.manifest.sig"
	local artifact_key_file="${artifact_file}.public-key.der"
	local artifact_keys=(
{{range .ArtifactPublicKeys}}		'{{.DER}}'
{{end}}	)
	local artifact_key artifact_valid=0 artifact_size artifact_digest
	local artifact_curl_args=()
	if [ "${#artifact_keys[@]}" -eq 0 ]; then
		errorf 'No trusted artifact signing keys in this install script.\n'
		return 1
	fi
	command -v openssl >/dev/null 2>&1 || { errorf 'OpenSSL is required to verify the installer.\n'; return 1; }
	if [ -n "$proxy" ]; then artifact_curl_args=(-x "$proxy"); fi
	installer_curl "${artifact_curl_args[@]}" --fail --silent --show-error --max-time 30 --max-filesize 4096 "${artifact_url}.manifest${url_suffix}" -o "$artifact_manifest" || return 1
	installer_curl "${artifact_curl_args[@]}" --fail --silent --show-error --max-time 30 --max-filesize 1024 "${artifact_url}.manifest.sig${url_suffix}" -o "$artifact_signature" || return 1
	[ "$(wc -c < "$artifact_manifest")" -le 4096 ] && [ "$(wc -c < "$artifact_signature")" -le 1024 ] || return 1
	for artifact_key in "${artifact_keys[@]}"; do
		printf '%s' "$artifact_key" | openssl base64 -d -A > "$artifact_key_file" || return 1
		if openssl dgst -sha256 -keyform DER -verify "$artifact_key_file" -signature "$artifact_signature" "$artifact_manifest" >/dev/null 2>&1; then
			artifact_valid=1
			break
		fi
	done
	if [ "$artifact_valid" -ne 1 ]; then errorf 'Invalid installer signature.\n'; return 1; fi
	if [ "$(wc -l < "$artifact_manifest")" -ne 8 ] ||
		[ "$(sed -n '1p' "$artifact_manifest")" != 'datakit-artifact-v1' ] ||
		[ "$(sed -n '2p' "$artifact_manifest")" != 'installer' ] ||
		[ "$(sed -n '3p' "$artifact_manifest")" != '{{.Version}}' ] ||
		[ "$(sed -n '4p' "$artifact_manifest")" != "$os" ] ||
		[ "$(sed -n '5p' "$artifact_manifest")" != "$arch" ] ||
		[ "$(sed -n '6p' "$artifact_manifest")" != "$installer_file" ]; then
		errorf 'Installer signature does not match the requested version or platform.\n'
		return 1
	fi
	artifact_size=$(sed -n '7p' "$artifact_manifest")
	case "$artifact_size" in ''|*[!0-9]*) return 1 ;; esac
	if [ "$artifact_size" -ne "$(wc -c < "$artifact_file")" ]; then errorf 'Installer size mismatch.\n'; return 1; fi
	artifact_digest=$(openssl dgst -sha256 "$artifact_file" | awk '{print $NF}')
	if [ "$artifact_digest" != "$(sed -n '8p' "$artifact_manifest")" ]; then errorf 'Installer SHA-256 mismatch.\n'; return 1; fi
}
# curl may echo mirror and proxy URLs on failure or in verbose mode.
installer_curl() {
	if [[ "$* $http_proxy $https_proxy $all_proxy $ALL_PROXY $HTTP_PROXY $HTTPS_PROXY" == *[?@]* ]]; then
		local status
		curl "$@" 2>/dev/null || {
			status=$?
			errorf 'Download failed (curl exit %s).' "$status"
			return "$status"
		}
	else
		curl "$@"
	fi
}
# End of artifact verification.

domain="
static.guance.com
openway.guance.com
dflux-dial.guance.com
static.dataflux.cn
openway.dataflux.cn
dflux-dial.dataflux.cn
zhuyun-static-files-production.oss-cn-hangzhou.aliyuncs.com
"

sudo_cmd=''
if type sudo >/dev/null 2>&1; then
	# detect root user
	if [ "$UID" != "0" ]; then
		sudo_cmd='sudo'
	fi
fi

##################
# colors
##################
RED="\033[31m"
CLR="\033[0m"

errorf() {
  msg=$1
  shift
  printf "${RED}[E] $msg ${CLR}\n" "$@" >&2
}

compare_kernel_ge_3_2() {
	kernel_release=$(uname -r 2>/dev/null || true)
	kernel_major=$(printf "%s" "$kernel_release" | cut -d. -f1)
	kernel_minor=$(printf "%s" "$kernel_release" | cut -d. -f2)

	case "$kernel_major" in
		''|*[!0-9]*)
			return 0
			;;
	esac

	case "$kernel_minor" in
		''|*[!0-9]*)
			return 0
			;;
	esac

	if [ "$kernel_major" -gt 3 ]; then
		return 0
	fi

	if [ "$kernel_major" -eq 3 ] && [ "$kernel_minor" -ge 2 ]; then
		return 0
	fi

	return 1
}

compare_macos_ge_12() {
	mac_version=$(sw_vers -productVersion 2>/dev/null || true)
	mac_major=$(printf "%s" "$mac_version" | cut -d. -f1)

	case "$mac_major" in
		''|*[!0-9]*)
			return 0
			;;
	esac

	if [ "$mac_major" -ge 12 ]; then
		return 0
	fi

	return 1
}

##################
# Set Variables
##################

# Detect OS/Arch

arch=
case $(uname -m) in

	"x86_64")
		arch="amd64"
		;;

	"i386" | "i686")
		arch="386"
		;;

	"aarch64")
		arch="arm64"
		;;

	"arm" | "armv7l")
		arch="arm"
		;;

	"arm64")
		arch="arm64"
		;;

	*)
		# shellcheck disable=SC2059
		printf "${RED}[E] Unsupported arch $(uname -m) ${CLR}\n"
		exit 1
		;;
esac

os="linux"

if [[ "$OSTYPE" == "darwin"* ]]; then
	if [[ $arch != "amd64" ]] && [[ $arch != "arm64" ]]; then # Darwin only support amd64 and arm64
		# shellcheck disable=SC2059
		printf "${RED}[E] Darwin only support amd64/arm64.${CLR}\n"
		exit 1;
	fi

	os="darwin"

	# Rosetta reports x86_64 on Apple Silicon; select the native installer.
	if [[ "$arch" == "amd64" ]] && [[ $(sysctl -n sysctl.proc_translated 2>/dev/null || true) == "1" ]]; then
		arch="arm64"
	fi
fi

printf "* Detect OS/Arch ${os}/${arch}\n"

v1_fallback=0
if [ "$os" = "linux" ]; then
	if ! compare_kernel_ge_3_2; then
		if [ "${DK_ALLOW_V1_FALLBACK:-0}" != "1" ]; then
			errorf "Unsupported Linux kernel: %s. DataKit 2.x requires kernel >= 3.2. Use a 1.x installer on this host." "$(uname -r)"
			exit 1
		fi
		v1_fallback=1
	fi
fi

if [ "$os" = "darwin" ]; then
	if ! compare_macos_ge_12; then
		errorf "Unsupported macOS version: %s. DataKit 2.x requires macOS >= 12. Use a 1.x installer on this host." "$(sw_vers -productVersion 2>/dev/null || echo unknown)"
		exit 1
	fi
fi

cmd=()

# Select installer
installer_base_url="https://{{.InstallBaseURL}}"

if [ -n "$DK_INSTALLER_BASE_URL" ]; then
	installer_base_url=$DK_INSTALLER_BASE_URL
	cmd+=("--installer_base_url=$DK_INSTALLER_BASE_URL")
	printf '* Set installer_base_url\n'
fi

installer_file="installer-${os}-${arch}-{{.Version}}"
printf "* Detect installer ${installer_file}\n"

# Keep the mirror query on requests, after each artifact path.
mirror_path=${installer_base_url%%[?#]*}
mirror_suffix=${installer_base_url#"$mirror_path"}
installer_url="${mirror_path%/}/${installer_file}"

tmpdir=$(mktemp -d -p .) # create tmpdir under current dir
trap 'rm -rf "$tmpdir"' EXIT INT TERM

installer_bin=${tmpdir}/dk-installer-{{.Version}}

verbose_mode=
if [ -n "$DK_VERBOSE" ]; then
	verbose_mode="-v"
	printf "* Set verbose_mode => ON\n"
fi

if [ -n "$DK_DATAWAY" ]; then
	cmd+=("--dataway=$DK_DATAWAY")
	printf "* Set dataway\n"
fi

if [ -n "$DK_WAL_WORKERS" ]; then
	cmd+=("--wal-workers=$DK_WAL_WORKERS")
	printf "* Set WAL workers => $DK_WAL_WORKERS\n"
fi

if [ -n "$DK_WAL_CAPACITY" ]; then
	cmd+=("--wal-capacity=$DK_WAL_CAPACITY")
	printf "* Set WAL disk capacity(GB) => $DK_WAL_CAPACITY\n"
fi

if [ -n "$DK_LITE" ]; then
	cmd+=("--lite=$DK_LITE")
	printf "* Set lite => ON\n"
fi

if [ -n "$DK_ELINKER" ]; then
	cmd+=("--elinker=$DK_ELINKER")
	printf "* Set elinker => $DK_ELINKER\n"
fi

if [ -n "$DK_APM_INSTRUMENTATION_ENABLED" ]; then
	cmd+=("--apm-instrumentation-enabled=$DK_APM_INSTRUMENTATION_ENABLED")
	printf "* Set apm-instrumentation-enabled => $DK_APM_INSTRUMENTATION_ENABLED\n"
fi

if [ -n "$DK_SINKER_GLOBAL_CUSTOMER_KEYS" ]; then
	cmd+=("--sinker-global-customer-keys=$DK_SINKER_GLOBAL_CUSTOMER_KEYS")
	printf "* Set global_customer_keys => ${DK_SINKER_GLOBAL_CUSTOMER_KEYS}\n"
fi

if [ -n "$DK_DATAWAY_ENABLE_SINKER" ]; then
	cmd+=("--enable-dataway-sinker=1")
	printf "* Set dataway_sinker => ON\n"
fi

upgrade=
if [ -n "$DK_UPGRADE" ]; then
	upgrade=$DK_UPGRADE
	cmd+=("--upgrade")
	printf "* Set upgrade => ON\n"
fi

if [ -n "$DK_HTTP_SOCKET" ]; then
	cmd+=("--http-socket=$DK_HTTP_SOCKET")
	printf "* Set http-socket => ${DK_HTTP_SOCKET}\n"
fi

if [ -n "$DK_UPGRADE_MANAGER" ]; then
	cmd+=("--upgrade-manager=$DK_UPGRADE_MANAGER")
	printf "* Set upgrade-manager => ON\n"
fi

if [ -n "$DK_DEF_INPUTS" ]; then
	cmd+=("--enable-inputs=$DK_DEF_INPUTS")
	printf "* Set def-inputs => ${DK_DEF_INPUTS} \n"
fi

if [ -n "$DK_MEASUREMENT_VERSION" ]; then
	cmd+=("--measurement-version=$DK_MEASUREMENT_VERSION")
	printf "* Set measurement-version => ${DK_MEASUREMENT_VERSION} \n"
fi

if [ -n "$DK_INSTALL_RUM_SYMBOL_TOOLS" ]; then
	cmd+=("--install-rum-symbol-tools=1")
	printf "* Set install-rum-symbol-tools => ON\n"
fi

if [ -n "$DK_HTTP_PUBLIC_APIS" ]; then
	cmd+=("--http-public-apis=$DK_HTTP_PUBLIC_APIS")
	printf "* Set http-public-apis => ${DK_HTTP_PUBLIC_APIS} \n"
fi

if [ -n "$DK_GLOBAL_HOST_TAGS" ]; then
	cmd+=("--global-host-tags=$DK_GLOBAL_HOST_TAGS")
	printf "* Set global-host-tags => ${DK_GLOBAL_HOST_TAGS} \n"
fi

if [ -n "$DK_GLOBAL_ELECTION_TAGS" ]; then
	cmd+=("--global-election-tags=$DK_GLOBAL_ELECTION_TAGS")
	printf "* Set global-election-tags => ${DK_GLOBAL_ELECTION_TAGS} \n"
fi

if [ -n "$DK_CLOUD_PROVIDER" ]; then
	cmd+=("--cloud-provider=$DK_CLOUD_PROVIDER")
	printf "* Set cloud-provider => ${DK_CLOUD_PROVIDER} \n"
fi

if [ -n "$DK_NAMESPACE" ]; then
	cmd+=("--namespace=$DK_NAMESPACE")
	printf "* Set namespace => ${DK_NAMESPACE} \n"
fi

if [ -n "$DK_HTTP_LISTEN" ]; then
	cmd+=("--listen=$DK_HTTP_LISTEN")
	printf "* Set http-listen => ${DK_HTTP_LISTEN} \n"
fi

if [ -n "$DK_HTTP_PORT" ]; then
	cmd+=("--port=$DK_HTTP_PORT")
	printf "* Set http-port => ${DK_HTTP_PORT} \n"
fi

if [ -n "$DK_INSTALL_ONLY" ]; then
	cmd+=("--install-only=1")
	printf "* Set install-only => ON \n"
fi

if [ -n "$DK_DCA_WEBSOCKET_SERVER" ]; then
	cmd+=("--dca-websocket-server=$DK_DCA_WEBSOCKET_SERVER")
	printf '* Set dca-websocket-server\n'
fi

if [ -n "$DK_DCA_ENABLE" ]; then
	cmd+=("--dca-enable=$DK_DCA_ENABLE")
	printf "* Set dca-enable => ON \n"
fi

if [ -n "$DK_PPROF_LISTEN" ]; then
	cmd+=("--pprof-listen=$DK_PPROF_LISTEN")
	printf "* Set pprof-listen => ${DK_PPROF_LISTEN} \n"
fi

if [ -n "$DK_INSTALL_IPDB" ]; then
	cmd+=("--ipdb-type=$DK_INSTALL_IPDB")
	printf "* Set ipdb-type => ${DK_INSTALL_IPDB} \n"
fi

if [ -n "$DK_INSTALL_EXTERNALS" ]; then
	cmd+=("--install-externals=$DK_INSTALL_EXTERNALS")
	printf "* Set install-externals => ON \n"
fi

proxy=""
if [ -n "$HTTP_PROXY" ]; then
	proxy=$HTTP_PROXY
	printf '* Set HTTP proxy\n'
fi

if [ -n "$HTTPS_PROXY" ]; then
	proxy=$HTTPS_PROXY
	printf '* Set HTTPS proxy\n'
fi

# check nginx proxy
proxy_type=""
if [ -n "$DK_PROXY_TYPE" ]; then
	proxy_type=$DK_PROXY_TYPE
	proxy_type=$(echo "$proxy_type" | tr '[:upper:]' '[:lower:]') # => lowercase
	printf "* Set proxy type => $proxy_type\n"

	if [ "$proxy_type" = "nginx" ]; then
		# env DK_NGINX_IP has the highest priority on proxy level
		if [ -n "$DK_NGINX_IP" ]; then
			proxy=$DK_NGINX_IP
			if [ "$proxy" != "" ]; then
				printf "* Set nginx proxy => $DK_NGINX_IP \n"

				for i in $domain; do
					updateHosts "$proxy" "$i"
				done
			fi
			proxy=""
		fi
	fi
fi

if [ -n "$proxy" ]; then
	cmd+=("--proxy=$proxy")
fi

if [ "$v1_fallback" = "1" ]; then
	v2_base_url="${mirror_path%/}"
	case "$v2_base_url" in
		*/datakit-v2)
			v1_base_url="${v2_base_url%/datakit-v2}/datakit"
			;;
		*)
			errorf "Cannot derive the 1.x source: installer base URL must end with /datakit-v2"
			exit 1
			;;
	esac

	printf '* Linux kernel %s requires DataKit 1.x; using the 1.x install script\n' "$kernel_release"
	v1_curl_args=()
	if [ -n "$proxy" ]; then
		v1_curl_args=(-x "$proxy")
	elif [ "$proxy_type" = "nginx" ] && [ -n "$DK_NGINX_IP" ]; then
		v1_curl_args=(--noproxy '*')
	fi
	v1_script=$(installer_curl "${v1_curl_args[@]}" --fail --location --show-error "$v1_base_url/install.sh$mirror_suffix") || exit $?
	if [ -z "$v1_script" ]; then
		errorf "Downloaded 1.x install script is empty"
		exit 1
	fi

	# Run with the v1 source and return the child's status without continuing.
	(
		export DK_INSTALLER_BASE_URL="$v1_base_url$mirror_suffix"
		# The 1.x script prints these URLs and settings verbatim.
		if [[ "$DK_INSTALLER_BASE_URL $DK_DATAWAY $DK_GIT_URL $HTTP_PROXY $HTTPS_PROXY $http_proxy $https_proxy $all_proxy $ALL_PROXY" == *[?@]* ||
		      -n "$DK_INPUT_CONFIGS$DK_GIT_KEY_PW$DK_CRYPTO_AES_KEY" ]]; then
			eval "$v1_script" >/dev/null 2>&1
		else
			eval "$v1_script"
		fi
	)
	exit $?
fi

if [ -n "$DK_HOSTNAME" ]; then
	cmd+=("--env_hostname=$DK_HOSTNAME")
	printf "* Set env-hostname => $DK_HOSTNAME \n"
fi

if [ -n "$DK_LIMIT_CPUMAX" ]; then
	cmd+=("--limit-cpumax=$DK_LIMIT_CPUMAX")
	printf "* Set limit-cpumax => $DK_LIMIT_CPUMAX. Deprecated: use DK_LIMIT_CPUCORES \n"
fi

if [ -n "$DK_LIMIT_CPUCORES" ]; then
	cmd+=("--limit-cpucores=$DK_LIMIT_CPUCORES")
	printf "* Set limit-cpucores => $DK_LIMIT_CPUCORES\n"
fi

if [ -n "$DK_LIMIT_MEMMAX" ]; then
	cmd+=("--limit-memmax=$DK_LIMIT_MEMMAX")
	printf "* Set limit-memmax => $DK_LIMIT_MEMMAX \n"
fi

if [ -n "$DK_LIMIT_DISABLED" ]; then
	cmd+=("--limit-disabled=1")
	printf "* Set limit-disabled => ON \n"
fi

if [ -n "$DK_INSTALL_LOG" ]; then
	cmd+=("--install-log=$DK_INSTALL_LOG")
	printf "* Set install-log => $DK_INSTALL_LOG \n"
fi

if [ -n "$DK_CONFD_BACKEND" ]; then
	cmd+=("--confd-backend=$DK_CONFD_BACKEND")
fi

if [ -n "$DK_CONFD_BASIC_AUTH" ]; then
	cmd+=("--confd-basic-auth=$DK_CONFD_BASIC_AUTH")
fi

if [ -n "$DK_CONFD_CLIENT_CA_KEYS" ]; then
	cmd+=("--confd-client-ca-keys=$DK_CONFD_CLIENT_CA_KEYS")
fi

if [ -n "$DK_CONFD_CLIENT_CERT" ]; then
	cmd+=("--confd-client-cert=$DK_CONFD_CLIENT_CERT")
fi

if [ -n "$DK_CONFD_CLIENT_KEY" ]; then
	cmd+=("--confd-client-key=$DK_CONFD_CLIENT_KEY")
fi

if [ -n "$DK_CONFD_BACKEND_NODES" ]; then
	cmd+=("--confd-backend-nodes=$DK_CONFD_BACKEND_NODES")
fi

if [ -n "$DK_CONFD_PASSWORD" ]; then
	cmd+=("--confd-password=$DK_CONFD_PASSWORD")
fi

if [ -n "$DK_CONFD_SCHEME" ]; then
	cmd+=("--confd-scheme=$DK_CONFD_SCHEME")
fi

if [ -n "$DK_CONFD_SEPARATOR" ]; then
	cmd+=("--confd-separator=$DK_CONFD_SEPARATOR")
fi

if [ -n "$DK_CONFD_USERNAME" ]; then
	cmd+=("--confd-username=$DK_CONFD_USERNAME")
fi

if [ -n "$DK_CONFD_ACCESS_KEY" ]; then
	cmd+=("--confd-access-key=$DK_CONFD_ACCESS_KEY")
fi

if [ -n "$DK_CONFD_SECRET_KEY" ]; then
	cmd+=("--confd-secret-key=$DK_CONFD_SECRET_KEY")
fi

if [ -n "$DK_CONFD_CIRCLE_INTERVAL" ]; then
	cmd+=("--confd-circle-interval=$DK_CONFD_CIRCLE_INTERVAL")
fi

if [ -n "$DK_CONFD_CONFD_NAMESPACE" ]; then
	cmd+=("--confd-confd-namespace=$DK_CONFD_CONFD_NAMESPACE")
fi

if [ -n "$DK_CONFD_PIPELINE_NAMESPACE" ]; then
	cmd+=("--confd-pipeline-namespace=$DK_CONFD_PIPELINE_NAMESPACE")
fi

if [ -n "$DK_CONFD_REGION" ]; then
	cmd+=("--confd-region=$DK_CONFD_REGION")
fi

if [ -n "$DK_GIT_URL" ]; then
	cmd+=("--git-url=$DK_GIT_URL")
	printf "* Set git-url\n"
fi

if [ -n "$DK_GIT_KEY_PATH" ]; then
	cmd+=("--git-key-path=$DK_GIT_KEY_PATH")
	printf "* Set git-key-path => $DK_GIT_KEY_PATH \n"
fi

if [ -n "$DK_GIT_KEY_PW" ]; then
	cmd+=("--git-key-pw=$DK_GIT_KEY_PW")
	printf "* Set git-key-pw\n"
fi

if [ -n "$DK_GIT_BRANCH" ]; then
	cmd+=("--git-branch=$DK_GIT_BRANCH")
	printf "* Set git-branch => $DK_GIT_BRANCH \n"
fi

if [ -n "$DK_GIT_INTERVAL" ]; then
	cmd+=("--git-pull-interval=$DK_GIT_INTERVAL")
	printf "* Set git-pull-interval => $DK_GIT_INTERVAL \n"
fi

if [ -n "$DK_ENABLE_ELECTION" ]; then
	cmd+=("--enable-election=$DK_ENABLE_ELECTION")
	printf "* Set enable-election => $DK_ENABLE_ELECTION \n"
fi

if [ -n "$DK_RUM_ORIGIN_IP_HEADER" ]; then
	cmd+=("--rum-origin-ip-header=$DK_RUM_ORIGIN_IP_HEADER")
	printf "* Set rum-origin-ip-header => $DK_RUM_ORIGIN_IP_HEADER \n"
fi

if [ -n "$DK_DISABLE_404PAGE" ]; then
	cmd+=("--disable-404page=$DK_DISABLE_404PAGE")
	printf "* Set disable-404page => $DK_DISABLE_404PAGE \n"
fi

if [ -n "$DK_LOG_LEVEL" ]; then
	cmd+=("--log-level=$DK_LOG_LEVEL")
	printf "* Set log-level => $DK_LOG_LEVEL \n"
fi

if [ -n "$DK_LOG" ]; then
	cmd+=("--log=$DK_LOG")
	printf "* Set log => $DK_LOG \n"
fi

if [ -n "$DK_GIN_LOG" ]; then
	cmd+=("--gin-log=$DK_GIN_LOG")
	printf "* Set gin-log => $DK_GIN_LOG \n"
fi

if [ -n "$DK_USER_NAME" ]; then
	cmd+=("--user-name=$DK_USER_NAME")
	printf "* Set user-name => $DK_USER_NAME \n"
fi

if [ -n "$DK_CRYPTO_AES_KEY" ]; then
	cmd+=("--crypto-aes_key=$DK_CRYPTO_AES_KEY")
	printf "* Set crypto-aes_key\n"
fi

if [ -n "$DK_CRYPTO_AES_KEY_FILE" ]; then
	cmd+=("--crypto-aes_key_file=$DK_CRYPTO_AES_KEY_FILE")
	printf "* Set crypto-aes_key_file => $DK_CRYPTO_AES_KEY_FILE \n"
fi

if [ -n "$DK_INPUT_CONFIGS" ]; then
	cmd+=("--input-configs=$DK_INPUT_CONFIGS")
	printf "* Set input-configs\n"
fi

printf "* Apply all DK_* envs done.\n"

##################
# Try install...
##################
# shellcheck disable=SC2059
rm -rf $installer_bin
if [[ "$mirror_path" == *@* ]]; then
	printf '* Downloading %s\n' "$installer_file"
else
	printf '* Downloading %s\n' "$installer_url"
fi

if [ "$proxy" ]; then # add proxy for curl
	# shellcheck disable=SC2086
	installer_curl $verbose_mode -x "$proxy" --fail --progress-bar "$installer_url$mirror_suffix" > "$installer_bin"
else
	# shellcheck disable=SC2086
	installer_curl $verbose_mode --fail --progress-bar "$installer_url$mirror_suffix" > "$installer_bin"
fi

# Authenticate before execution, including private HTTP mirrors.
verify_installer "$installer_url" "$installer_bin" "$mirror_suffix" || exit 1

# Set executable
chmod +x $installer_bin

if [ "$upgrade" ]; then
	# shellcheck disable=SC2059
	printf "* Upgrading DataKit...\n"
else
	printf "* Installing DataKit...\n"
fi

$sudo_cmd $installer_bin "${cmd[@]}"
