# One-shot Windows build for pigo-desktop.
# Run from a NORMAL terminal (not from inside the WorkBuddy agent session):
#   powershell -NoProfile -ExecutionPolicy Bypass -File build-windows-local.ps1
# or just double-click build-windows-local.cmd
#
# The one thing this script exists to get right: pigo-desktop.exe imports
# comctl32!TaskDialogIndirect statically, so it only starts when the image
# carries an RT_MANIFEST/1 asking for Microsoft.Windows.Common-Controls 6.0.0.0.
# Without it the loader binds comctl32 v5, Windows shows
#   "无法定位程序输入点 TaskDialogIndirect 于动态链接库 ...\pigo-desktop.exe 上"
# and the process dies before main() with 0xC0000139. tauri-build's winres is
# patched out on this machine (.vendor/tauri-build, because the sandbox blocks
# build scripts from spawning rc.exe), so the manifest is injected after the
# link -- which means every re-link silently strips it again. The pipeline below
# is ordered so nothing can re-link after the injection, and it proves that with
# a hash comparison plus a manifest inspection.
param(
    [string]$Bundles = "nsis",
    # Optional: portable directories (e.g. D:\pigo-desktop) to refresh with the
    # freshly built binaries. Without this switch the script only *reports* a
    # stale portable copy, because overwriting a running app's exe fails.
    [string[]]$SyncPortable = @()
)

$ErrorActionPreference = "Stop"
$BuildStart = Get-Date
$Root = "D:\Workspace\golang\pigo-desktop\desktop"
$Log  = Join-Path $Root "build-windows-local.log"
Set-Location $Root
Set-Content -Path $Log -Value "Build started $(Get-Date -Format o)" -Encoding UTF8

$script:MainExe = Join-Path $Root "target\release\pigo-desktop.exe"

function Step([string]$Message) {
    Write-Host "`n==> $Message" -ForegroundColor Cyan
    Add-Content -Path $Log -Value "`n==> $Message" -Encoding UTF8
}

function Fail([string]$Message) {
    Write-Host "`nERROR: $Message" -ForegroundColor Red
    Add-Content -Path $Log -Value "ERROR: $Message" -Encoding UTF8
    Write-Host "Full log: $Log" -ForegroundColor Yellow
    exit 1
}

# A Test-Path guard is not a build. Skipping a step because an old artifact
# exists is how a stale CLI (vcs.revision 2e6e937) and a manifest-less exe were
# shipped: every step now runs, and its output must be newer than $BuildStart.
function Assert-Fresh([string]$Path, [string]$What) {
    if (-not (Test-Path $Path)) { Fail "$What 未生成：$Path" }
    $stamp = (Get-Item $Path).LastWriteTime
    if ($stamp -lt $BuildStart.AddSeconds(-2)) {
        Fail ("$What 没有被本次构建重写（时间戳 $stamp 早于构建开始 $BuildStart）。" +
              "这就是历史上发布旧 CLI / 缺 manifest 的根因：构建命令没有真正执行。请检查上一条命令的输出。")
    }
    Add-Content -Path $Log -Value ("fresh: {0} ({1})" -f $Path, $stamp) -Encoding UTF8
}

# Run a command through the log and fail the build on a non-zero exit code.
function Invoke-Logged([string]$What, [scriptblock]$Command) {
    & $Command 2>&1 | Tee-Object -FilePath $Log -Append
    if ($LASTEXITCODE -ne 0) { Fail "$What 失败 (exit $LASTEXITCODE)" }
}

# ---------- toolchain ----------
$CargoBin = "C:\Users\Administrator\.cargo\bin"
$GoBin    = "D:\go\go-1.27.3\bin"
$env:PATH = "$CargoBin;$GoBin;" + $env:PATH
$env:RUSTUP_TOOLCHAIN = "stable-x86_64-pc-windows-msvc"

$VcVars = "C:\Program Files (x86)\Microsoft Visual Studio\2022\BuildTools\VC\Auxiliary\Build\vcvars64.bat"
if (Test-Path $VcVars) {
    Step "使用官方 VS Build Tools (MSVC + Windows SDK)"
    # Import the environment produced by vcvars64.bat into this process.
    $lines = & cmd.exe /c "`"$VcVars`" >nul && set"
    foreach ($line in $lines) {
        if ($line -match '^([^=]+)=(.*)$') {
            [Environment]::SetEnvironmentVariable($Matches[1], $Matches[2], "Process")
        }
    }
} else {
    Step "官方 VS 未安装完成，使用 .msvc 自建最小工具链"
    $Mini = Join-Path $Root ".msvc"
    # Rust compilation does not need the C SDK headers; it only needs the
    # linker/import libs. The SQLite bundled-C path is bypassed via .cargo/config.toml
    # (LIBSQLITE3_SYS_USE_PKG_CONFIG=1), so windows.h is NOT required.
    foreach ($required in @("bin\cl.exe", "bin\link.exe", "bin\lib.exe", "lib\sqlite3.lib")) {
        if (-not (Test-Path (Join-Path $Mini $required))) {
            Fail "自建工具链缺少 $required。请先完成 VS Build Tools 的 C++ 工具链安装（UAC 弹窗点“是”），或运行：setup.exe modify --installPath `"C:\Program Files (x86)\Microsoft Visual Studio\2022\BuildTools`" --add Microsoft.VisualStudio.Workload.VCTools --includeRecommended --quiet --norestart"
        }
    }
    $env:PATH = "$Mini\bin;" + $env:PATH
    $env:LIB = "$Mini\lib"
    $env:INCLUDE = "$Mini\include"
    $env:CC_x86_64_pc_windows_msvc = "$Mini\bin\cl.exe"
    $env:AR_x86_64_pc_windows_msvc = "$Mini\bin\lib.exe"
}

# Node: desktop/package.json pins `packageManager: pnpm@11.18.0`, and pnpm 11
# needs Node >= 22.13. This machine only has Node 16 (the C:\nvm4w default link)
# and 18.20.4 (D:\node-v18.20.4-win-x64). So put the newest local Node first and
# switch the automatic package-manager version bump off, which lets the globally
# installed pnpm 10.6.5 do the work instead of dying with
#   "This version of pnpm requires at least Node.js v22.13".
$env:npm_config_manage_package_manager_versions = "false"
$NodeMin = [version]"18.12.0"
$NodeCandidates = @("D:\node-v18.20.4-win-x64")
$pathNode = (Get-Command node.exe -ErrorAction SilentlyContinue).Source
if ($pathNode) { $NodeCandidates += (Split-Path $pathNode -Parent) }
if (Test-Path "C:\nvm4w") {
    $NodeCandidates += Get-ChildItem "C:\nvm4w" -Directory -ErrorAction SilentlyContinue |
        Where-Object { $_.Name -match '^v\d' } | ForEach-Object { $_.FullName }
}
$NodeBin = $null
$NodeVersion = $null
foreach ($cand in ($NodeCandidates | Select-Object -Unique)) {
    $exe = Join-Path $cand "node.exe"
    if (-not (Test-Path $exe)) { continue }
    $v = (& $exe -v 2>$null)
    if (-not $v) { continue }
    $v = $v.TrimStart("v")
    if ([version]$v -lt $NodeMin) { continue }
    if (-not $NodeBin -or [version]$v -gt [version]$NodeVersion) { $NodeBin = $cand; $NodeVersion = $v }
}
if (-not $NodeBin) {
    Fail "找不到 Node >= $NodeMin（渲染器与 Tauri CLI 需要）。已尝试：$($NodeCandidates -join ', ')"
}
$env:PATH = "$NodeBin;" + $env:PATH
Add-Content -Path $Log -Value "node v$NodeVersion ($NodeBin), pnpm version manager disabled" -Encoding UTF8
Step "node v$NodeVersion  ($NodeBin)"

# Native tools write warnings to stderr, and PowerShell 5.1 turns a merged
# stderr line into a terminating NativeCommandError under the "Stop" preference
# above — one Rust warning would abort the whole build. Every native call below
# is judged by $LASTEXITCODE instead, so relax the preference from here on.
$ErrorActionPreference = "Continue"

$Python = (Get-Command python -ErrorAction SilentlyContinue).Source
if (-not $Python) { $Python = (Get-Command py -ErrorAction SilentlyContinue).Source }
if (-not $Python) { Fail "未找到 python.exe / py.exe，Windows 资源注入需要 Python 3" }

$Manifest = Join-Path $Root "apps\desktop-tauri\src-tauri\pigo-desktop.exe.manifest"
$Icon     = Join-Path $Root "apps\desktop-tauri\build\icon.ico"
$Embed    = Join-Path $Root "scripts\embed-manifest.py"
foreach ($f in @($Manifest, $Icon, $Embed)) {
    if (-not (Test-Path $f)) { Fail "资源注入所需文件不存在：$f" }
}

# ---------- 1/6 pigo CLI ----------
# pigo.exe is neither a cargo artifact nor the sidecar: it is the standalone Go
# CLI, and the desktop shell only spawns it for the remote-control channel
# (`pigo im serve`, Feishu/WeChat). remote_channel.rs::resolve_binary() looks
# for a sibling of pigo-desktop.exe, so tauri.windows.conf.json bundles
# dist\pigo.exe to the installer root. Go's build cache makes this a few
# seconds; shipping a stale CLI is the far worse failure, so never skip it.
Step "[1/6] go build ./cmd/pigo -> dist\pigo.exe"
$RepoRoot = Split-Path $Root -Parent
$PigoOut  = Join-Path $Root "dist\pigo.exe"
New-Item -ItemType Directory -Force -Path (Split-Path $PigoOut -Parent) | Out-Null
$PrevCgo = $env:CGO_ENABLED
$env:CGO_ENABLED = "0"
Push-Location $RepoRoot
try {
    $PigoVersion = (& git.exe describe --tags --always --dirty 2>$null | Select-Object -First 1)
    if (-not $PigoVersion) { $PigoVersion = "dev" }
    $PigoCommit = (& git.exe rev-parse --short HEAD 2>$null | Select-Object -First 1)
    if (-not $PigoCommit) { $PigoCommit = "none" }
    $PigoDate = (Get-Date).ToUniversalTime().ToString("yyyy-MM-ddTHH:mm:ssZ")
    $PigoLdflags = "-s -w -X main.version=$PigoVersion -X main.commit=$PigoCommit -X main.date=$PigoDate"
    & go.exe build -trimpath -ldflags $PigoLdflags -o $PigoOut .\cmd\pigo 2>&1 | Tee-Object -FilePath $Log -Append
    if ($LASTEXITCODE -ne 0) { Fail "pigo CLI 构建失败 (exit $LASTEXITCODE)" }
} finally {
    Pop-Location
    if ($null -eq $PrevCgo) { Remove-Item Env:CGO_ENABLED -ErrorAction SilentlyContinue } else { $env:CGO_ENABLED = $PrevCgo }
}
Assert-Fresh $PigoOut "pigo CLI"
# Prove the bundled CLI is the code in this working tree, not a leftover.
$PigoVcs = (& go.exe version -m $PigoOut 2>$null | Select-String 'vcs.revision|main.version') -join "; "
Add-Content -Path $Log -Value "pigo CLI: $PigoVcs" -Encoding UTF8
Step "pigo CLI: $PigoVcs"

# ---------- 2/6 Rust host-core ----------
Step "[2/6] cargo build --release -p host-core"
Invoke-Logged "host-core 编译" { & cargo.exe build --release -p host-core }
$HostExe = Join-Path $Root "target\release\pi-desktop-host-core.exe"
# cargo is incremental: an unchanged crate legitimately leaves the binary alone,
# so only require that the build reported success and the artifact exists.
if (-not (Test-Path $HostExe)) { Fail "未生成 $HostExe（host-core 编译失败？）" }
Add-Content -Path $Log -Value ("host-core: {0}" -f (Get-Item $HostExe).LastWriteTime) -Encoding UTF8

# ---------- 3/6 Go sidecar ----------
Step "[3/6] node scripts\build-agent.mjs"
Invoke-Logged "sidecar 构建" { & node.exe "scripts\build-agent.mjs" }
$AgentExe = Join-Path $Root "sidecar\build\pi-go-desktop-agent.exe"
Assert-Fresh $AgentExe "pi-go-desktop-agent.exe"

# ---------- 4/6 renderer ----------
Step "[4/6] pnpm --filter `"@pi-desktop/desktop...`" build"
Invoke-Logged "前端构建" { & pnpm.cmd --filter "@pi-desktop/desktop..." build }
$Dist = Join-Path $Root "apps\desktop-tauri\dist\index.html"
Assert-Fresh $Dist "前端 dist/index.html"

# ---------- 5/6 compile + parse the installer ----------
# `tauri build` also *generates* target\release\nsis\x64\installer.nsi, which is
# what the packaging pass below reuses. Doing it first means every later step
# runs with the exact environment (TAURI_CONFIG, features) the CLI uses, so the
# packaging pass finds cargo up to date and cannot re-link the exe.
Step "[5/6] tauri build --bundles $Bundles  -- 首次会下载 NSIS，请耐心等待"
Push-Location (Join-Path $Root "apps\desktop-tauri")
try {
    Invoke-Logged "Tauri 编译+打包" { & pnpm.cmd dlx "@tauri-apps/cli@^2" build --bundles $Bundles }
} finally {
    Pop-Location
}

# ---------- 6/6 inject resources, then package ----------
Step "[6/6] 注入 Common-Controls 清单 + 图标，然后重新打包"
$InjectedHash = $null
$BundledWithResources = $false
for ($attempt = 1; $attempt -le 2; $attempt++) {
    if ($attempt -gt 1) {
        Step "[6/6] 第 2 次尝试：上一次打包把注入的资源重新链接掉了"
    }

    # A clean baseline is mandatory. embed-manifest.py restores <exe>.bak before
    # injecting, so a .bak left by an earlier build becomes the shipped binary
    # (historically: "装完还是旧 UI"). Delete both and let tauri re-link: cargo
    # relinks because its output is gone, and nothing else has changed.
    Remove-Item $script:MainExe, "$($script:MainExe).bak" -Force -ErrorAction SilentlyContinue
    Step "[6a] 重新链接干净的 exe（tauri build --no-bundle，仅链接，不打包）"
    Push-Location (Join-Path $Root "apps\desktop-tauri")
    try {
        Invoke-Logged "Tauri 重新链接" { & pnpm.cmd dlx "@tauri-apps/cli@^2" build --no-bundle --bundles $Bundles }
    } finally {
        Pop-Location
    }
    Assert-Fresh $script:MainExe "pigo-desktop.exe（链接产物）"
    $beforeOut = & $Python $Embed $script:MainExe $Manifest --check 2>&1
    if (($beforeOut -join "`n") -match 'RESOURCE-CHECK: OK') {
        Fail "重新链接后的 exe 竟然已经带资源，说明 [6a] 没有真正重链接。请手动删除 target\release\pigo-desktop.exe 及其 .bak 后重试。"
    }

    Step "[6b] 注入 RT_MANIFEST + 图标"
    Invoke-Logged "资源注入" { & $Python $Embed $script:MainExe $Manifest --icon $Icon }
    $InjectedHash = (Get-FileHash $script:MainExe -Algorithm SHA256).Hash

    Step "[6c] 校验 manifest（不是“有资源目录”，而是真的 Common-Controls v6）"
    $checkOut = & $Python $Embed $script:MainExe $Manifest --check 2>&1
    $checkCode = $LASTEXITCODE
    Add-Content -Path $Log -Value ($checkOut -join "`n") -Encoding UTF8
    Write-Host ($checkOut -join "`n")
    if ($checkCode -ne 0) { Fail "注入后校验失败（会把 TaskDialogIndirect 错误发出去）" }

    Step "[6d] 打包（cargo 已是最新，不应发生重链接）"
    Push-Location (Join-Path $Root "apps\desktop-tauri")
    try {
        Invoke-Logged "Tauri 打包" { & pnpm.cmd dlx "@tauri-apps/cli@^2" build --bundles $Bundles }
    } finally {
        Pop-Location
    }

    Step "[6e] 校验打包后 exe 与注入产物完全一致"
    $afterHash = (Get-FileHash $script:MainExe -Algorithm SHA256).Hash
    $checkOut = & $Python $Embed $script:MainExe $Manifest --check 2>&1
    $checkCode = $LASTEXITCODE
    Add-Content -Path $Log -Value ($checkOut -join "`n") -Encoding UTF8
    if ($afterHash -eq $InjectedHash -and $checkCode -eq 0) {
        Write-Host "exe SHA256 $afterHash 未变，安装包里就是注入过的二进制" -ForegroundColor Green
        $BundledWithResources = $true
        break
    }
    Write-Host "打包过程中 cargo 重新链接，注入的 manifest 被冲掉，本次安装包不可用，正在重试…" -ForegroundColor Yellow
    Add-Content -Path $Log -Value ("retry: exe hash changed during bundling ({0} -> {1})" -f $InjectedHash, $afterHash) -Encoding UTF8
}
if (-not $BundledWithResources) {
    Fail "两次尝试后 exe 仍被重新链接覆盖（会复现 TaskDialogIndirect / 0xC0000139）。请检查 target\release\pigo-desktop.exe 是否被安全软件改写。"
}

# ---------- verify the CLI actually made it into the bundle ----------
# Tauri silently renders no File line when a resources source is missing, so a
# missing pigo.exe would otherwise only surface as a broken remote-control page
# on the customer's machine.
$NsiScript = Join-Path $Root "target\release\nsis\x64\installer.nsi"
if (Test-Path $NsiScript) {
    $NsiText = Get-Content $NsiScript -Raw
    if ($NsiText -notmatch 'oname=pigo\.exe') {
        Fail "安装包脚本里没有 pigo.exe（检查 tauri.windows.conf.json 的 resources 映射与 dist\pigo.exe 是否生成）"
    }
    Add-Content -Path $Log -Value "verified: installer.nsi bundles pigo.exe" -Encoding UTF8
}

# ---------- dev convenience ----------
# A portable run of target\release\pigo-desktop.exe resolves the CLI as its
# sibling too, so mirror the fresh binary there. The installer reads
# dist\pigo.exe, so this copy cannot affect the bundle.
$ReleaseDir = Join-Path $Root "target\release"
if (Test-Path $ReleaseDir) {
    Copy-Item $PigoOut (Join-Path $ReleaseDir "pigo.exe") -Force
}

# ---------- portable copies ----------
# The exe handed to a user is usually a portable directory, not the installer.
# A portable copy left behind by an earlier build is the exact file that shows
# the TaskDialogIndirect dialog, so report it loudly and only overwrite it when
# -SyncPortable is passed (a running app locks its exe).
$PortableCandidates = @("D:\pigo-desktop", "D:\pigo-desktop-visual") + $SyncPortable
foreach ($dir in ($PortableCandidates | Select-Object -Unique)) {
    if (-not (Test-Path $dir)) { continue }
    $portableExe = Join-Path $dir "pigo-desktop.exe"
    if (-not (Test-Path $portableExe)) { continue }
    $hash = (Get-FileHash $portableExe -Algorithm SHA256).Hash
    if ($hash -eq $InjectedHash) {
        Step "便携目录 $dir 已是最新构建"
        continue
    }
    $stamp = (Get-Item $portableExe).LastWriteTime
    $msg = "便携目录 $dir 里的 pigo-desktop.exe 不是本次构建（$stamp，SHA256 $($hash.Substring(0,12))…）。直接运行它会弹 TaskDialogIndirect 错误。"
    if ($SyncPortable -contains $dir) {
        Step "同步便携目录 $dir"
        foreach ($pair in @(
            @($script:MainExe, (Join-Path $dir "pigo-desktop.exe")),
            @($PigoOut,          (Join-Path $dir "pigo.exe")),
            @($HostExe,          (Join-Path $dir "bin\pi-desktop-host-core.exe")),
            @($AgentExe,         (Join-Path $dir "bin\pi-go-desktop-agent.exe"))
        )) {
            $src, $dst = $pair
            if (-not (Test-Path (Split-Path $dst -Parent))) { New-Item -ItemType Directory -Force -Path (Split-Path $dst -Parent) | Out-Null }
            try {
                Copy-Item $src $dst -Force -ErrorAction Stop
            } catch {
                Fail "复制到 $dst 失败：$($_.Exception.Message)。若应用正在运行，请先退出后重跑。"
            }
        }
        $newHash = (Get-FileHash (Join-Path $dir "pigo-desktop.exe") -Algorithm SHA256).Hash
        if ($newHash -ne $InjectedHash) { Fail "同步后 $dir 的 exe 哈希仍不一致" }
        Write-Host "已同步：$dir" -ForegroundColor Green
    } else {
        Write-Host "`nWARNING: $msg" -ForegroundColor Yellow
        Write-Host "         关闭应用后运行： .\build-windows-local.ps1 -SyncPortable '$dir'" -ForegroundColor Yellow
        Add-Content -Path $Log -Value "stale portable: $dir ($hash)" -Encoding UTF8
    }
}

# ---------- result ----------
$BundleRoot = Join-Path $Root "target\release\bundle"
$Installers = Get-ChildItem -Path $BundleRoot -Recurse -Include *.msi,*.exe -ErrorAction SilentlyContinue |
    Where-Object { $_.FullName -match '\\bundle\\(nsis|msi)\\' -and $_.LastWriteTime -ge $BuildStart }
if (-not $Installers) { Fail "本次没有生成新的安装包（检查 $BundleRoot）" }

Step "构建完成"
$MainExeInfo = Get-Item $script:MainExe
Write-Host ("  pigo-desktop.exe  SHA256 {0}  ({1:N1} MB)" -f $InjectedHash, ($MainExeInfo.Length / 1MB)) -ForegroundColor Green
Add-Content -Path $Log -Value "pigo-desktop.exe SHA256 $InjectedHash" -Encoding UTF8
$Installers | ForEach-Object {
    $line = "  {0}  ({1:N1} MB, SHA256 {2})" -f $_.FullName, ($_.Length / 1MB), (Get-FileHash $_.FullName -Algorithm SHA256).Hash
    Write-Host $line -ForegroundColor Green
    Add-Content -Path $Log -Value $line -Encoding UTF8
}
Write-Host "`nFull log: $Log" -ForegroundColor Yellow
