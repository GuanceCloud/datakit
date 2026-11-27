# dk_upgrader: supports mirror query parameters
# DataKit install script for Windows
# Tue Aug 10 22:47:16 PDT 2021
# Author: tanb

Set-ExecutionPolicy Bypass -scope Process -Force
$ErrorActionPreference = 'Stop'


# The bootstrap script must be trusted before this function is executed.
function Verify-InstallerArtifact($ArtifactUrl, $ArtifactFile, $ArtifactArch, $DownloadOptions, $UrlSuffix) {
	# Windows treats <executable>.manifest as an application manifest; keep signature metadata separate.
	$manifestFile = "$ArtifactFile.artifact-manifest"
	$signatureFile = "$ArtifactFile.manifest.sig"
	$publicKeys = @(
{{range .ArtifactPublicKeys}}		@{ Modulus = '{{.Modulus}}'; Exponent = '{{.Exponent}}' }
{{end}}	)
	if ($publicKeys.Count -eq 0) { throw 'No trusted artifact signing keys in this install script' }
	$metadataOptions = @{}
	if ($DownloadOptions.ContainsKey('ProxyUsage')) { $metadataOptions.ProxyUsage = $DownloadOptions.ProxyUsage }
	if ($DownloadOptions.ContainsKey('ProxyList')) { $metadataOptions.ProxyList = $DownloadOptions.ProxyList }
	Start-InstallerTransfer "$ArtifactUrl.manifest$UrlSuffix" $manifestFile $metadataOptions
	Start-InstallerTransfer "$ArtifactUrl.manifest.sig$UrlSuffix" $signatureFile $metadataOptions
	if ((Get-Item $manifestFile).Length -gt 4096 -or (Get-Item $signatureFile).Length -gt 1024) { throw 'Artifact signature metadata exceeds limit' }
	$manifest = [System.IO.File]::ReadAllBytes($manifestFile)
	$signature = [System.IO.File]::ReadAllBytes($signatureFile)
	$valid = $false
	foreach ($key in $publicKeys) {
		$rsa = New-Object System.Security.Cryptography.RSACryptoServiceProvider
		$rsa.PersistKeyInCsp = $false
		try {
			$parameters = New-Object System.Security.Cryptography.RSAParameters
			$parameters.Modulus = [Convert]::FromBase64String($key.Modulus)
			$parameters.Exponent = [Convert]::FromBase64String($key.Exponent)
			$rsa.ImportParameters($parameters)
			if ($rsa.VerifyData($manifest, 'SHA256', $signature)) { $valid = $true; break }
		} finally { $rsa.Dispose() }
	}
	if (-not $valid) { throw 'Invalid installer signature' }
	$fields = [System.IO.File]::ReadAllLines($manifestFile)
	$expectedName = "installer-windows-$ArtifactArch-{{.Version}}.exe"
	if ($fields.Length -ne 8 -or $fields[0] -cne 'datakit-artifact-v1' -or $fields[1] -cne 'installer' -or
		$fields[2] -cne '{{.Version}}' -or $fields[3] -cne 'windows' -or $fields[4] -cne $ArtifactArch -or $fields[5] -cne $expectedName) {
		throw 'Installer signature does not match the requested version or platform'
	}
	if ($fields[6] -notmatch '^\d+$' -or [long]$fields[6] -ne (Get-Item $ArtifactFile).Length) { throw 'Installer size mismatch' }
	if ((Get-FileHash -Algorithm SHA256 -LiteralPath $ArtifactFile).Hash -ine $fields[7]) { throw 'Installer SHA-256 mismatch' }
}
function Start-InstallerTransfer($Source, $Destination, $Options) {
	try {
		Start-BitsTransfer -Source $Source -Destination $Destination -ErrorAction Stop @Options
	} catch {
		if ($Source -match '[?@]' -or $Options.ProxyList -match '[?@]') { throw 'Download from configured source failed.' }
		throw
	}
}
# End of artifact verification.

# See https://stackoverflow.com/a/4647985/342348
function Write-COutput($ForegroundColor) {
	# save the current color
	$fc = $host.UI.RawUI.ForegroundColor

	# set the new color
	$host.UI.RawUI.ForegroundColor = $ForegroundColor

	# output
	if ($args) {
		Write-Output $args
	}
	else {
		$input | Write-Output
	}

# restore the original color
	$host.UI.RawUI.ForegroundColor = $fc
}

# https://gist.github.com/markembling/173887
# usage: remove-host $file $args[1]
function remove-host([string]$filename, [string]$hostname) {
	$c = Get-Content $filename
	$newLines = @()

	foreach ($line in $c) {
		$bits = [regex]::Split($line, "\t+")
		if ($bits.count -eq 2) {
			if ($bits[1] -ne $hostname) {
				$newLines += $line
			}
		} else {
			$newLines += $line
		}
	}

	# Write file
	Clear-Content $filename
	foreach ($line in $newLines) {
		$line | Out-File -encoding ASCII -append $filename
	}
}

function Write-CErr($msg) {
	Write-COutput red "[E] $msg"
}

##########################
# Detect variables
##########################

$cmd = @()

$windowsMajorVersion = [Environment]::OSVersion.Version.Major
if ($windowsMajorVersion -lt 10 -and $env:DK_ALLOW_V1_FALLBACK -ne "1") {
	Write-CErr "Unsupported Windows version: $([Environment]::OSVersion.VersionString). DataKit 2.x requires Windows major version >= 10 (Win10/Server2016+). Use a 1.x installer on this host."
	exit 1
}

$installer_base_url="https://{{.InstallBaseURL}}"
$x = [Environment]::GetEnvironmentVariable("DK_INSTALLER_BASE_URL")
if ($x -ne $null) {
	$installer_base_url = $x
	$cmd += "--installer_base_url=$x"
	Write-COutput green "* Set installer_base_url"
}

$mirrorPath = ($installer_base_url -split '[?#]', 2)[0]
$mirrorSuffix = $installer_base_url.Substring($mirrorPath.Length)

$domain = @(
	"static.guance.com"
	"openway.guance.com"
	"dflux-dial.guance.com"

	"static.dataflux.cn"
	"openway.dataflux.cn"
	"dflux-dial.dataflux.cn"

	"zhuyun-static-files-production.oss-cn-hangzhou.aliyuncs.com"
)

# Note: following DK_* not support under Windows
#
# DK_VERBOSE                  : Verbose mode not support under Windows, it seems that bitstransfer do not got `-v` like options.
# DK_INSTALL_RUM_SYMBOL_TOOLS : There was no source map related tools under Windows
# DK_INSTALL_EXTERNALS        : All external inputs(eBPF/oracle/...) not working under Windows
# DK_USER_NAME: We must use administrator under Windows.

$x = [Environment]::GetEnvironmentVariable("DK_UPGRADE")
if ($x -ne $null) {
	$upgrade = $x
	$cmd += "--upgrade"
	Write-COutput green ("* Set upgrade => ON" )
}

$x = [Environment]::GetEnvironmentVariable("DK_WAL_WORKERS")
if ($x -ne $null) {
	$cmd += "--wal-workers=$x"
	Write-COutput green ("* Set WAL workers => $x" )
}

$x = [Environment]::GetEnvironmentVariable("DK_WAL_CAPACITY")
if ($x -ne $null) {
	$cmd += "--wal-capacity=$x"
	Write-COutput green ("* Set WAL disk capacity(GB) => $x" )
}

$x = [Environment]::GetEnvironmentVariable("DK_HTTP_PUBLIC_APIS")
if ($x -ne $null) {
	$cmd += "--http-public-apis=$x"
	Write-COutput green ("* Set http_public_apis => $x" )
}

$x = [Environment]::GetEnvironmentVariable("DK_UPGRADE_MANAGER")
if ( ($x -ne $null) -and ($x -gt 0) ) {
	$cmd += "--upgrade-manager=1"
	Write-COutput green ("* Set upgrade_manager => ON" )
}

$x = [Environment]::GetEnvironmentVariable("DK_DATAWAY")
if ($x -ne $null) {
	$cmd += "--dataway=$x"
	Write-COutput green ("* Set dataway" )
}

$x = [Environment]::GetEnvironmentVariable("DK_HTTP_LISTEN")
if ($x -ne $null) {
	$cmd += "--listen=$x"
	Write-COutput green "* Set http_listen => $x"
}

$x = [Environment]::GetEnvironmentVariable("DK_HTTP_PORT")
if ($x -ne $null) {
	$cmd += "--port=$x"
	Write-COutput green "* Set http_port => $x"
}

$x = [Environment]::GetEnvironmentVariable("DK_NAMESPACE")
if ($x -ne $null) {
	$cmd += "--namespace=$x"
	Write-COutput green "* Set namespace => $x"
}

$x = [Environment]::GetEnvironmentVariable("DK_CLOUD_PROVIDER")
if ($x -ne $null) {
	$cmd += "--cloud-provider=$x"
	Write-COutput green "* Set cloud_provider => $x"
}

$x = [Environment]::GetEnvironmentVariable("DK_DEF_INPUTS")
if ($x -ne $null) {
	$cmd += "--enable-inputs=$x"
	Write-COutput green "* Set def_inputs => $x"
}

$x = [Environment]::GetEnvironmentVariable("DK_MEASUREMENT_VERSION")
if ($x -ne $null) {
	$cmd += "--measurement-version=$x"
	Write-COutput green "* Set measurement_version => $x"
}

$proxy=""
$x = [Environment]::GetEnvironmentVariable("HTTP_PROXY")
if ($x -ne $null) {
	$proxy = $x
	Write-COutput green "* Set HTTP proxy"
}

$x = [Environment]::GetEnvironmentVariable("HTTPS_PROXY")
if ($x -ne $null) {
	$proxy = $x
	Write-COutput green "* Set HTTPS proxy"
}

# check nginx proxy
$proxy_type=""
$x = [Environment]::GetEnvironmentVariable("DK_PROXY_TYPE")
if ($x -ne $null) {
	$proxy_type = $x
	$proxy_type.ToLower()
	Write-COutput green "* Set proxy_type => $proxy_type"
	if ($proxy_type -eq "nginx") {
		# env DK_NGINX_IP has highest priority on proxy level
		$x = ""
			$x = [Environment]::GetEnvironmentVariable("DK_NGINX_IP")
			if ($x -ne $null -or $x -ne "") {
				$proxy = $x
				Write-COutput green "* Set nginx proxy => $proxy"

				# 更新 hosts
				foreach ( $node in $domain )
				{
					remove-host $env:windir\System32\drivers\etc\hosts $node
					Add-Content -Path $env:windir\System32\drivers\etc\hosts -Value "`n$proxy`t$node" -Force
				}
				$proxy=""
			}
	}
}

if ($proxy -ne "") {
	$cmd += "--proxy=$proxy"
}

if ($windowsMajorVersion -lt 10) {
	$v1_base_url = $mirrorPath.TrimEnd('/')
	if (-not $v1_base_url.EndsWith('/datakit-v2')) {
		Write-CErr "Cannot derive the 1.x source: installer base URL must end with /datakit-v2"
		exit 1
	}
	$v1_base_url = $v1_base_url.Substring(0, $v1_base_url.Length - '/datakit-v2'.Length) + '/datakit'
	Write-COutput green "* Windows version $([Environment]::OSVersion.VersionString) requires DataKit 1.x; using the 1.x install script"

	$v1_tmp_dir = Join-Path $env:TEMP ("dk-v1-" + [Guid]::NewGuid().ToString())
	$v1_script_path = Join-Path $v1_tmp_dir "install.ps1"
	$v1_previous_source = $env:DK_INSTALLER_BASE_URL
	$v1_previous_error_action = $ErrorActionPreference
	$v1_exit_code = 1
	$quietV1 = $false
	try {
		New-Item -ItemType Directory -Path $v1_tmp_dir -ErrorAction Stop | Out-Null
		Import-Module BitsTransfer -ErrorAction Stop
		$v1_download_args = @{}
		if ($proxy -ne "") {
			$v1_download_args = @{ ProxyUsage = "Override"; ProxyList = $proxy }
		} elseif ($proxy_type -eq "nginx" -and $env:DK_NGINX_IP) {
			$v1_download_args = @{ ProxyUsage = "NoProxy" }
		}
		Start-InstallerTransfer "$v1_base_url/install.ps1$mirrorSuffix" $v1_script_path $v1_download_args
		if ((Get-Item $v1_script_path -ErrorAction Stop).Length -eq 0) {
			throw "Downloaded 1.x install script is empty"
		}

		# Inherit installation/upgrade settings, but use the v1 download source.
		$env:DK_INSTALLER_BASE_URL = $v1_base_url + $mirrorSuffix
		$ErrorActionPreference = "Stop"
		$LASTEXITCODE = 0
		# The 1.x script prints these URLs and settings verbatim.
		$quietV1 = "$installer_base_url $env:DK_DATAWAY $env:DK_GIT_URL $env:HTTP_PROXY $env:HTTPS_PROXY" -match '[?@]' -or
			$env:DK_INPUT_CONFIGS -or $env:DK_GIT_KEY_PW -or $env:DK_CRYPTO_AES_KEY
		if ($quietV1) {
			& $v1_script_path *> $null
		} else {
			& $v1_script_path
		}
		$v1_exit_code = $LASTEXITCODE
	} catch {
		if ($quietV1) { Write-CErr "DataKit 1.x fallback failed" }
		else { Write-CErr "DataKit 1.x fallback failed: $_" }
	} finally {
		$ErrorActionPreference = $v1_previous_error_action
		$env:DK_INSTALLER_BASE_URL = $v1_previous_source
		Remove-Item $v1_tmp_dir -Recurse -Force -ErrorAction SilentlyContinue
	}
	exit $v1_exit_code
}

$x = [Environment]::GetEnvironmentVariable("DK_HOSTNAME")
if ($x -ne $null) {
	$cmd += "--env_hostname=$x"
	Write-COutput green "* Set hostname => $x"
}

$x = [Environment]::GetEnvironmentVariable("DK_GLOBAL_HOST_TAGS")
if ($x -ne $null) {
	$cmd += "--global-host-tags=$x"
	Write-COutput green "* Set global_host_tags => $x"
}

$x = [Environment]::GetEnvironmentVariable("DK_GLOBAL_ELECTION_TAGS")
if ($x -ne $null) {
	$cmd += "--global-election-tags=$x"
	Write-COutput green "* Set global_election_tags => $x"
}

$x = [Environment]::GetEnvironmentVariable("DK_INSTALL_ONLY")
if ($x -ne $null) {
	$cmd += "--install-only=1"
	Write-COutput green "* Set install_only => ON"
}

$x = [Environment]::GetEnvironmentVariable("DK_LIMIT_DISABLED")
if ($x -ne $null) {
	$cmd += "--limit-disabled=1"
	Write-COutput green "* Set limit_disabled => ON"
}

$x = [Environment]::GetEnvironmentVariable("DK_LIMIT_CPUMAX")
if ($x -ne $null) {
	$cmd += "--limit-cpumax=$x"
	Write-COutput green "* Set limit_cpumax => $x. Deprecated: use DK_LIMIT_CPUCORES"
}

$x = [Environment]::GetEnvironmentVariable("DK_LIMIT_CPUCORES")
if ($x -ne $null) {
	$cmd += "--limit-cpucores=$x"
	Write-COutput green "* Set limit_cpucores=> $x"
}

$x = [Environment]::GetEnvironmentVariable("DK_LIMIT_MEMMAX")
if ($x -ne $null) {
	$cmd += "--limit-memmax=$x"
	Write-COutput green "* Set limit_memmax => $x"
}

$x = [Environment]::GetEnvironmentVariable("DK_DCA_WEBSOCKET_SERVER")
if ($x -ne $null) {
	$cmd += "--dca-websocket-server=$x"
	Write-COutput green "* Set dca_websocket_server"
}

$x = [Environment]::GetEnvironmentVariable("DK_DCA_ENABLE")
if ($x -ne $null) {
	$cmd += "--dca-enable=$x"
	Write-COutput green "* Set dca_enable => ON"
}

$x = [Environment]::GetEnvironmentVariable("DK_PPROF_LISTEN")
if ($x -ne $null) {
	$cmd += "--pprof-listen=$x"
	Write-COutput green "* Set pprof_listen => $x"
}

$x = [Environment]::GetEnvironmentVariable("DK_INSTALL_LOG")
if ($x -ne $null) {
	$cmd += "--install-log=$x"
	Write-COutput green "* Set install_log => $x"
}

$x = [Environment]::GetEnvironmentVariable("DK_LITE")
if ($x -ne $null) {
	$cmd += "--lite=$x"
	Write-COutput green "* Set lite => ON"
}

$x = [Environment]::GetEnvironmentVariable("DK_ELINKER")
if ($x -ne $null) {
	$cmd += "--elinker=$x"
	Write-COutput green "* Set elinker => ON"
}


$x = [Environment]::GetEnvironmentVariable("DK_CONFD_BACKEND")
if ($x -ne $null) {
	$cmd += "--confd-backend=$x"
	Write-COutput green "* Set confd backend"

	$x = [Environment]::GetEnvironmentVariable("DK_CONFD_BASIC_AUTH")
	if ($x -ne $null) {
		$cmd += "--confd-basic-auth=$x"
		Write-COutput green "* Set confd_basic_auth"
	}
	$x = [Environment]::GetEnvironmentVariable("DK_CONFD_CLIENT_CA_KEYS")
	if ($x -ne $null) {
		$cmd += "--confd-client-ca-keys=$x"
		Write-COutput green "* Set confd_client_ca_keys"
	}
	$x = [Environment]::GetEnvironmentVariable("DK_CONFD_CLIENT_CERT")
	if ($x -ne $null) {
		$cmd += "--confd-client-cert=$x"
		Write-COutput green "* Set confd_client_cert"
	}
	$x = [Environment]::GetEnvironmentVariable("DK_CONFD_CLIENT_KEY")
	if ($x -ne $null) {
		$cmd += "--confd-client-key=$x"
		Write-COutput green "* Set confd_client_key"
	}
	$x = [Environment]::GetEnvironmentVariable("DK_CONFD_BACKEND_NODES")
	if ($x -ne $null) {
		$cmd += "--confd-backend-nodes=$x"
		Write-COutput green "* Set confd_backend_nodes"
	}
	$x = [Environment]::GetEnvironmentVariable("DK_CONFD_PASSWORD")
	if ($x -ne $null) {
		$cmd += "--confd-password=$x"
		Write-COutput green "* Set confd_password"
	}
	$x = [Environment]::GetEnvironmentVariable("DK_CONFD_SCHEME")
	if ($x -ne $null) {
		$cmd += "--confd-scheme=$x"
		Write-COutput green "* Set confd_scheme"
	}
	$x = [Environment]::GetEnvironmentVariable("DK_CONFD_SEPARATOR")
	if ($x -ne $null) {
		$cmd += "--confd-separator=$x"
		Write-COutput green "* Set confd_separator"
	}
	$x = [Environment]::GetEnvironmentVariable("DK_CONFD_USERNAME")
	if ($x -ne $null) {
		$cmd += "--confd-username=$x"
		Write-COutput green "* Set confd_username"
	}
	$x = [Environment]::GetEnvironmentVariable("DK_CONFD_ACCESS_KEY")
	if ($x -ne $null) {
		$cmd += "--confd-access-key=$x"
		Write-COutput green "* Set confd_access_key"
	}
	$x = [Environment]::GetEnvironmentVariable("DK_CONFD_SECRET_KEY")
	if ($x -ne $null) {
		$cmd += "--confd-secret-key=$x"
		Write-COutput green "* Set confd_secret_key"
	}
	$x = [Environment]::GetEnvironmentVariable("DK_CONFD_CIRCLE_INTERVAL")
	if ($x -ne $null) {
		$cmd += "--confd-circle-interval=$x"
		Write-COutput green "* Set confd_circle_interval"
	}
	$x = [Environment]::GetEnvironmentVariable("DK_CONFD_CONFD_NAMESPACE")
	if ($x -ne $null) {
		$cmd += "--confd-confd-namespace=$x"
		Write-COutput green "* set confd_confd_namespace"
	}
	$x = [Environment]::GetEnvironmentVariable("DK_CONFD_PIPELINE_NAMESPACE")
	if ($x -ne $null) {
		$cmd += "--confd-pipeline-namespace=$x"
		Write-COutput green "* Set confd_pipeline_namespace"
	}
	$x = [Environment]::GetEnvironmentVariable("DK_CONFD_REGION")
	if ($x -ne $null) {
		$cmd += "--confd-region=$x"
		Write-COutput green "* Set confd_region"
	}
}

$x = [Environment]::GetEnvironmentVariable("DK_GIT_URL")
if ($x -ne $null) {
	$cmd += "--git-url=$x"
	Write-COutput green "* Set git_url"
}

$x = [Environment]::GetEnvironmentVariable("DK_GIT_KEY_PATH")
if ($x -ne $null) {
	$cmd += "--git-key-path=$x"
	Write-COutput green "* Set git_key_path => $x"
}

$x = [Environment]::GetEnvironmentVariable("DK_GIT_KEY_PW")
if ($x -ne $null) {
	$cmd += "--git-key-pw=$x"
	Write-COutput green "* Set git_key_pw"
}

$x = [Environment]::GetEnvironmentVariable("DK_GIT_BRANCH")
if ($x -ne $null) {
	$cmd += "--git-branch=$x"
	Write-COutput green "* Set git_branch => $x"
}

$x = [Environment]::GetEnvironmentVariable("DK_GIT_INTERVAL")
if ($x -ne $null) {
	$cmd += "--git-pull-interval=$x"
	Write-COutput green "* Set git_pull_interval => $x"
}

$x = [Environment]::GetEnvironmentVariable("DK_ENABLE_ELECTION")
if ($x -ne $null) {
	$cmd += "--enable-election=$x"
	Write-COutput green "* Set enable_election => $x"
}

$x = [Environment]::GetEnvironmentVariable("DK_DISABLE_404PAGE")
if ($x -ne $null) {
	$cmd += "--disable-404page=$x"
	Write-COutput green "* Set disable_404page => $x"
}

$x = [Environment]::GetEnvironmentVariable("DK_RUM_ORIGIN_IP_HEADER")
if ($x -ne $null) {
	$cmd += "--rum-origin-ip-header=$x"
	Write-COutput green "* Set rum_origin_ip_header => $x"
}

$x = [Environment]::GetEnvironmentVariable("DK_LOG_LEVEL")
if ($x -ne $null) {
	$cmd += "--log-level=$x"
	Write-COutput green "* Set log_level => $x"
}

$x = [Environment]::GetEnvironmentVariable("DK_LOG")
if ($x -ne $null) {
	$cmd += "--log=$x"
	Write-COutput green "* Set log => $x"
}

$x = [Environment]::GetEnvironmentVariable("DK_GIN_LOG")
if ($x -ne $null) {
	$cmd += "--gin-log=$x"
	Write-COutput green "* Set gin_log => $x"
}

$x = [Environment]::GetEnvironmentVariable("DK_INSTALL_IPDB")
if ($x -ne $null) {
	$cmd += "--ipdb-type=$x"
	Write-COutput green "* Set ipdb_type => $x"
}

$x = [Environment]::GetEnvironmentVariable("DK_DATAWAY_ENABLE_SINKER")
if ($x -ne $null) {
	$cmd += "--enable-dataway-sinker=$x"
	Write-COutput green "* Set dataway_sinker => ON"
}

$x = [Environment]::GetEnvironmentVariable("DK_SINKER_GLOBAL_CUSTOMER_KEYS")
if ($x -ne $null) {
	$cmd += "--sinker-global-customer-keys=$x"
	Write-COutput green "* Set global_customer_keys => $x"
}

$x = [Environment]::GetEnvironmentVariable("DK_CRYPTO_AES_KEY")
if ($x -ne $null) {
	$cmd += "--crypto-aes_key=$x"
	Write-COutput green "* Set crypto_aes_key"
}

$x = [Environment]::GetEnvironmentVariable("DK_CRYPTO_AES_KEY_FILE")
if ($x -ne $null) {
	$cmd += "--crypto-aes_key_file=$x"
	Write-COutput green "* Set crypto_aes_key_file => $x"
}

$x = [Environment]::GetEnvironmentVariable("DK_INPUT_CONFIGS")
if ($x -ne $null) {
	$cmd += "--input-configs=$x"
	Write-COutput green "* Set input_configs"
}

Write-COutput green "* Apply all DK_* envs done."

##########################
# Detect arch 32 or 64
##########################
$arch="386"
$arch_info = (Get-Process -Id $PID).StartInfo.EnvironmentVariables["PROCESSOR_ARCHITECTURE"];
if ([Environment]::Is64BitProcess -or [Environment]::Is64BitOperatingSystem -or $arch_info -eq "AMD64") {
	$arch = "amd64"
}

$installerName = "installer-windows-$arch-{{.Version}}.exe"
$installer_url = $mirrorPath.TrimEnd('/') + '/' + $installerName

# create temp dir
$timestamp = Get-Date -UFormat "%Y%m%d%H%M%S"
$randomNumber = Get-Random -Minimum 1000 -Maximum 9999
$tempFolderName = "Temp_dk_installer_files_{0}_{1}" -f $timestamp, $randomNumber
$tmpDir = Join-Path $env:TEMP $tempFolderName
New-Item -ItemType Directory -Path $tmpDir -Force

$installer=Join-Path $tmpDir ".dk-installer-{{.Version}}.exe"
$ps1_script=Join-Path $tmpDir ".install-{{.Version}}.ps1"

##########################
# try install...
##########################
if ($mirrorPath -match '@') { Write-COutput green "* Downloading $installerName" }
else { Write-COutput green "* Downloading $installer_url" }

if (Test-Path $installer) {
	Remove-Item $installer -Recurse -Force
}

Import-Module bitstransfer
$downloadOptions = @{}
if ($proxy -ne "") {
	$downloadOptions.ProxyUsage = 'Override'
	$downloadOptions.ProxyList = $proxy
}

Start-InstallerTransfer ($installer_url + $mirrorSuffix) $installer $downloadOptions
Verify-InstallerArtifact $installer_url $installer $arch $downloadOptions $mirrorSuffix

if ($upgrade -ne $null) { # upgrade
	Write-COutput green "* Upgrading DataKit...\n"
} else { # install new datakit
	Write-COutput green "* Installing DataKit...\n"
}

& $installer @cmd
if ($LASTEXITCODE -ne 0) {
	throw "DataKit installer failed with exit code $LASTEXITCODE. Installer files: $tmpDir"
}

# remove installer and the script.
Remove-Item $tmpDir -Recurse -Force
