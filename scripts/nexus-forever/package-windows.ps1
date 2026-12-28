# Use a clean build from the pinned upstream sources in nexus-preview.yml.
param([Parameter(Mandatory)][string]$Stage, [Parameter(Mandatory)][string]$OutputFile)
$ErrorActionPreference = 'Stop'
$PSNativeCommandUseErrorActionPreference = $true
function Get-VerifiedArchive($Name, $Url, $Hash) {
    $dest = Join-Path $Stage $Name
    curl.exe -fsSL --retry 3 --proto '=https' $Url -o $dest
    if ((Get-FileHash $dest).Hash -ne $Hash) { throw "Unexpected $Name digest" }
}
Get-VerifiedArchive mariadb.zip 'https://archive.mariadb.org/mariadb-11.4.10/winx64-packages/mariadb-11.4.10-winx64.zip' 'fb7c76f0804321ee373daa49145f2056d2d88f321b614130adeb05a1644ea003'
Get-VerifiedArchive otp.zip 'https://github.com/erlang/otp/releases/download/OTP-28.5.0.11/otp_win64_28.5.0.11.zip' 'ec976eb29b8a711d3a385cafd1f210a4678bb81beaba656e8e6b5ec3ae33e91c'
Get-VerifiedArchive OTP-LICENSE 'https://raw.githubusercontent.com/erlang/otp/OTP-28.5.0.11/LICENSE.txt' '809fa1ed21450f59827d1e9aec720bbc4b687434fa22283c6cb5dd82a47ab9c0'
Get-VerifiedArchive broker.zip 'https://github.com/rabbitmq/rabbitmq-server/releases/download/v4.3.9/rabbitmq-server-windows-4.3.9.zip' 'a26fdee18636097cca14a9bc8862d6c3a5e48fbb968df6cf16aafc0f11768a2c'
Get-VerifiedArchive python.zip 'https://www.python.org/ftp/python/3.13.12/python-3.13.12-embed-amd64.zip' '76f238f606250c87c6beac75dccd35ee99070a13490555936abb6cb64ecce3d0'
Copy-Item "$Stage/modules/NexusForever.Script.*.dll" "$Stage/run/WorldServer/"
Copy-Item upstream/LICENSE "$Stage/NEXUSFOREVER-LICENSE"
Copy-Item world/LICENSE "$Stage/WORLD-LICENSE"
New-Item -ItemType Directory "$Stage/world","$Stage/sdk/host/fxr" | Out-Null
foreach ($zone in 'Alizar','Instance','Isigrol','LiveEvent','Olyssia') {
    Copy-Item -Recurse "world/$zone" "$Stage/world/"
}
$sdk = Split-Path (Get-Command dotnet).Source
Copy-Item "$sdk/dotnet.exe","$sdk/LICENSE.txt","$sdk/ThirdPartyNotices.txt" "$Stage/sdk/"
Copy-Item -Recurse "$sdk/host/fxr/11.0.1" "$Stage/sdk/host/fxr/"
foreach ($runtime in 'Microsoft.NETCore.App','Microsoft.AspNetCore.App') {
    New-Item -ItemType Directory "$Stage/sdk/shared/$runtime" | Out-Null
    Copy-Item -Recurse "$sdk/shared/$runtime/11.0.1" "$Stage/sdk/shared/$runtime/"
}
python -B "$PSScriptRoot/windows_package.py" $Stage $OutputFile
