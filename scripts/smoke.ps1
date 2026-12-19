# smoke.ps1: a quick end-to-end check of a RUNNING mo-server, using curl.
#
# It sends real HTTP requests (the same ones you would type by hand) and checks
# the status code and the reply text. Each check prints PASS or FAIL.
#
# Usage (start the server first, in another terminal: go run ./cmd/mo-server):
#
#   powershell -File scripts/smoke.ps1
#   powershell -File scripts/smoke.ps1 -BaseUrl http://localhost:8001
#
# Everything it creates is named "smoke-..." and is deleted again at the end, so
# it will not touch your own jobs and nodes.

param(
    [string]$BaseUrl = "http://localhost:8000"
)

$pass = 0
$fail = 0

# A private temp folder for the request bodies. Removed at the end.
$tmp = Join-Path ([System.IO.Path]::GetTempPath()) ("miniorch-smoke-" + [guid]::NewGuid())
New-Item -ItemType Directory -Path $tmp | Out-Null

# Save text to a file (no byte-order mark) and return its path.
# We send bodies from files because quotes inside PowerShell commands are fragile.
function New-BodyFile($name, $text) {
    $path = Join-Path $tmp $name
    [System.IO.File]::WriteAllText($path, $text, (New-Object System.Text.UTF8Encoding($false)))
    return $path
}

# Send one request. Returns the status code and the body text.
#   $method  GET, POST, DELETE
#   $path    for example /nodes/smoke-node-a
#   $file    path of a body file to send, or $null for no body
function Send($method, $path, $file) {
    $out = Join-Path $tmp "reply.txt"
    $curlArgs = @("-s", "-o", $out, "-w", "%{http_code}", "-X", $method, "$BaseUrl$path")
    if ($file) {
        $curlArgs += @("-H", "Content-Type: application/json", "--data", "@$file")
    }
    $code = & curl.exe @curlArgs
    $body = ""
    if (Test-Path $out) {
        $text = Get-Content $out -Raw
        if ($text) { $body = $text.Trim() }
    }
    return [pscustomobject]@{ Code = [int]$code; Body = $body }
}

# Compare a reply with what we expect and print PASS or FAIL.
#   $wantCode  the status code we expect
#   $wantText  text the body must contain ("" = do not check)
#   $notText   text the body must NOT contain ("" = do not check)
function Check($label, $reply, $wantCode, $wantText = "", $notText = "") {
    $ok = ($reply.Code -eq $wantCode)
    if ($ok -and $wantText -ne "" -and -not $reply.Body.Contains($wantText)) { $ok = $false }
    if ($ok -and $notText -ne "" -and $reply.Body.Contains($notText)) { $ok = $false }

    if ($ok) {
        $script:pass++
        Write-Host ("PASS  " + $label) -ForegroundColor Green
    } else {
        $script:fail++
        Write-Host ("FAIL  " + $label) -ForegroundColor Red
        Write-Host ("      expected status " + $wantCode + " containing '" + $wantText + "'") -ForegroundColor Red
        Write-Host ("      got status " + $reply.Code + " body: " + $reply.Body) -ForegroundColor Red
    }
}

# Check a plain true/false condition (used for the sorting checks).
function Assert($label, $condition) {
    if ($condition) {
        $script:pass++
        Write-Host ("PASS  " + $label) -ForegroundColor Green
    } else {
        $script:fail++
        Write-Host ("FAIL  " + $label) -ForegroundColor Red
    }
}

# --- Is the server there? ----------------------------------------------------
$health = Send "GET" "/healthz" $null
if ($health.Code -ne 200) {
    Write-Host ("Cannot reach " + $BaseUrl + " (got status " + $health.Code + ").") -ForegroundColor Red
    Write-Host "Start the server first in another terminal:  go run ./cmd/mo-server"
    Remove-Item -Recurse -Force $tmp
    exit 1
}

# --- Request bodies ----------------------------------------------------------
$nodeA     = New-BodyFile "node-a.json"     '{"name":"smoke-node-a","spec":{"gpus":4}}'
$nodeB     = New-BodyFile "node-b.json"     '{"name":"smoke-node-b","spec":{"gpus":2},"status":{"phase":"NotReady"}}'
$nodeCpu   = New-BodyFile "node-cpu.json"   '{"name":"smoke-node-cpu","spec":{"gpus":0}}'
$nodeNeg   = New-BodyFile "node-neg.json"   '{"name":"smoke-bad","spec":{"gpus":-1}}'
$nodeNone  = New-BodyFile "node-none.json"  '{"spec":{"gpus":1}}'
$broken    = New-BodyFile "broken.json"     '{oops'
$job       = New-BodyFile "job.json"        '{"name":"smoke-job","spec":{"image":"pytorch","gpus":1,"priority":10}}'
$empty     = New-BodyFile "empty.json"      '{}'
$jobRun    = New-BodyFile "job-run.json"    '{"phase":"Running","node":"smoke-node-b"}'
$jobTypo   = New-BodyFile "job-typo.json"   '{"phase":"Runing"}'
$nodeDown  = New-BodyFile "node-down.json"  '{"phase":"NotReady"}'
$nodeUp    = New-BodyFile "node-up.json"    '{"phase":"Ready"}'
$nodeTypo  = New-BodyFile "node-typo.json"  '{"phase":"Dead"}'

# Remove leftovers from an earlier run that was interrupted.
foreach ($n in "smoke-node-a", "smoke-node-b", "smoke-node-cpu") { Send "DELETE" "/nodes/$n" $null | Out-Null }
Send "DELETE" "/jobs/smoke-job" $null | Out-Null

Write-Host ""
Write-Host ("Testing " + $BaseUrl) -ForegroundColor Cyan
Write-Host ""

# --- Health ------------------------------------------------------------------
Write-Host "Health" -ForegroundColor Cyan
Check "GET /healthz -> 200 ok" $health 200 "ok"

# --- Nodes: create -----------------------------------------------------------
Write-Host ""
Write-Host "Nodes: create" -ForegroundColor Cyan
Check "POST /nodes (valid) -> 201, phase Ready"            (Send "POST" "/nodes" $nodeA) 201 '"phase":"Ready"'
Check "POST /nodes (same name again) -> 409 already exists" (Send "POST" "/nodes" $nodeA) 409 "already exists"
Check "POST /nodes (caller sends NotReady) -> 201, server sets Ready" (Send "POST" "/nodes" $nodeB) 201 '"phase":"Ready"' "NotReady"
Check "POST /nodes (0 GPUs) -> 201, a CPU-only machine is fine"       (Send "POST" "/nodes" $nodeCpu) 201
Check "POST /nodes (negative GPUs) -> 400"                  (Send "POST" "/nodes" $nodeNeg) 400 "must not be negative"
Check "POST /nodes (no name) -> 400"                        (Send "POST" "/nodes" $nodeNone) 400 "name is required"
Check "POST /nodes (broken JSON) -> 400"                    (Send "POST" "/nodes" $broken) 400 "invalid JSON"

# --- Nodes: read -------------------------------------------------------------
Write-Host ""
Write-Host "Nodes: read" -ForegroundColor Cyan
$list = Send "GET" "/nodes" $null
Check "GET /nodes -> 200, contains our nodes" $list 200 "smoke-node-a"
$ia = $list.Body.IndexOf("smoke-node-a")
$ib = $list.Body.IndexOf("smoke-node-b")
$ic = $list.Body.IndexOf("smoke-node-cpu")
Assert "GET /nodes is sorted by name (a, then b, then cpu)" (($ia -ge 0) -and ($ia -lt $ib) -and ($ib -lt $ic))
Check "GET /nodes/smoke-node-a -> 200"                      (Send "GET" "/nodes/smoke-node-a" $null) 200 '"gpus":4'
Check "GET /nodes/smoke-nope -> 404 node not found"         (Send "GET" "/nodes/smoke-nope" $null) 404 "node not found"

# --- Nodes: delete -----------------------------------------------------------
Write-Host ""
Write-Host "Nodes: delete" -ForegroundColor Cyan
Check "DELETE /nodes/smoke-node-a -> 204"                   (Send "DELETE" "/nodes/smoke-node-a" $null) 204
Check "GET /nodes/smoke-node-a (after delete) -> 404"       (Send "GET" "/nodes/smoke-node-a" $null) 404
Check "DELETE /nodes/smoke-node-a (again) -> 404"           (Send "DELETE" "/nodes/smoke-node-a" $null) 404 "node not found"

# --- Jobs --------------------------------------------------------------------
Write-Host ""
Write-Host "Jobs" -ForegroundColor Cyan
Check "POST /jobs (valid) -> 201, phase Pending"            (Send "POST" "/jobs" $job) 201 '"phase":"Pending"'
Check "POST /jobs (same name again) -> 409"                 (Send "POST" "/jobs" $job) 409 "already exists"
Check "POST /jobs ({}) -> 400"                              (Send "POST" "/jobs" $empty) 400 "required"
Check "GET /jobs -> 200, contains our job"                  (Send "GET" "/jobs" $null) 200 "smoke-job"
Check "GET /jobs/smoke-job -> 200"                          (Send "GET" "/jobs/smoke-job" $null) 200 "pytorch"
Check "GET /jobs/smoke-nope -> 404 job not found"           (Send "GET" "/jobs/smoke-nope" $null) 404 "job not found"

# --- Jobs and nodes are separate lists --------------------------------------
Write-Host ""
Write-Host "Jobs and nodes are separate" -ForegroundColor Cyan
Check "GET /jobs/smoke-node-b (a node is not a job) -> 404" (Send "GET" "/jobs/smoke-node-b" $null) 404
Check "GET /nodes/smoke-job (a job is not a node) -> 404"   (Send "GET" "/nodes/smoke-job" $null) 404
$jobList = Send "GET" "/jobs" $null
Check "GET /jobs does not list nodes" $jobList 200 "" "smoke-node"

# --- Status updates ----------------------------------------------------------
# PUT /jobs/{name}/status and PUT /nodes/{name}/status change ONLY the status.
Write-Host ""
Write-Host "Status updates: jobs" -ForegroundColor Cyan
Check "PUT /jobs/smoke-job/status (Running on a node) -> 200"  (Send "PUT" "/jobs/smoke-job/status" $jobRun) 200 '"phase":"Running"'
Check "  the reply names the node and keeps the spec"           (Send "PUT" "/jobs/smoke-job/status" $jobRun) 200 '"image":"pytorch"'
Check "GET /jobs/smoke-job shows the saved status"             (Send "GET" "/jobs/smoke-job" $null) 200 '"node":"smoke-node-b"'
Check "PUT /jobs/smoke-job/status (typo in phase) -> 400"      (Send "PUT" "/jobs/smoke-job/status" $jobTypo) 400 "status.phase must be one of"
Check "PUT /jobs/smoke-job/status (broken JSON) -> 400"        (Send "PUT" "/jobs/smoke-job/status" $broken) 400 "invalid JSON"
Check "  a rejected update changed nothing (still Running)"    (Send "GET" "/jobs/smoke-job" $null) 200 '"phase":"Running"'
Check "PUT /jobs/smoke-nope/status (missing job) -> 404"       (Send "PUT" "/jobs/smoke-nope/status" $jobRun) 404 "job not found"
Check "GET /jobs/smoke-job/status (wrong method) -> 405"       (Send "GET" "/jobs/smoke-job/status" $null) 405

Write-Host ""
Write-Host "Status updates: nodes" -ForegroundColor Cyan
Check "PUT /nodes/smoke-node-b/status (NotReady) -> 200"       (Send "PUT" "/nodes/smoke-node-b/status" $nodeDown) 200 '"phase":"NotReady"'
Check "  the reply keeps the spec"                             (Send "GET" "/nodes/smoke-node-b" $null) 200 '"gpus":2'
Check "PUT /nodes/smoke-node-b/status (unknown phase) -> 400"  (Send "PUT" "/nodes/smoke-node-b/status" $nodeTypo) 400 "status.phase must be one of"
Check "PUT /nodes/smoke-node-b/status (broken JSON) -> 400"    (Send "PUT" "/nodes/smoke-node-b/status" $broken) 400 "invalid JSON"
Check "PUT /nodes/smoke-nope/status (missing node) -> 404"     (Send "PUT" "/nodes/smoke-nope/status" $nodeUp) 404 "node not found"
Check "a node going NotReady does not change its job"          (Send "GET" "/jobs/smoke-job" $null) 200 '"phase":"Running"'
Check "PUT /nodes/smoke-node-b/status (back to Ready) -> 200"  (Send "PUT" "/nodes/smoke-node-b/status" $nodeUp) 200 '"phase":"Ready"'

# --- Heartbeat ---------------------------------------------------------------
# POST /nodes/{name}/heartbeat is what the agent calls every few seconds. The
# SERVER writes the last-seen time, from its own clock.
Write-Host ""
Write-Host "Heartbeat" -ForegroundColor Cyan
Check "a node registered above already has a last-seen time"   (Send "GET" "/nodes/smoke-node-cpu" $null) 200 '"lastHeartbeat"'
Check "POST /nodes/smoke-node-b/heartbeat -> 200, time saved"  (Send "POST" "/nodes/smoke-node-b/heartbeat" $null) 200 '"lastHeartbeat"'
Check "GET /nodes/smoke-node-b shows the last-seen time"       (Send "GET" "/nodes/smoke-node-b" $null) 200 '"lastHeartbeat"'
Check "mark smoke-node-b NotReady"                             (Send "PUT" "/nodes/smoke-node-b/status" $nodeDown) 200 '"phase":"NotReady"'
Check "  marking NotReady keeps the last-seen time"            (Send "GET" "/nodes/smoke-node-b" $null) 200 '"lastHeartbeat"'
Check "a heartbeat brings a NotReady node back to Ready"       (Send "POST" "/nodes/smoke-node-b/heartbeat" $null) 200 '"phase":"Ready"'
Check "POST /nodes/smoke-nope/heartbeat (unknown node) -> 404" (Send "POST" "/nodes/smoke-nope/heartbeat" $null) 404 "node not found"
Check "  it did not create the node"                          (Send "GET" "/nodes/smoke-nope" $null) 404
Check "GET /nodes/smoke-node-b/heartbeat (wrong method) -> 405" (Send "GET" "/nodes/smoke-node-b/heartbeat" $null) 405

# --- Jobs: delete ------------------------------------------------------------
Write-Host ""
Write-Host "Jobs: delete" -ForegroundColor Cyan
Check "DELETE /jobs/smoke-job -> 204"                       (Send "DELETE" "/jobs/smoke-job" $null) 204
Check "DELETE /jobs/smoke-job (again) -> 404"               (Send "DELETE" "/jobs/smoke-job" $null) 404 "job not found"

# --- Clean up what is left ---------------------------------------------------
Send "DELETE" "/nodes/smoke-node-b" $null | Out-Null
Send "DELETE" "/nodes/smoke-node-cpu" $null | Out-Null
Remove-Item -Recurse -Force $tmp

# --- Result ------------------------------------------------------------------
Write-Host ""
$total = $pass + $fail
if ($fail -eq 0) {
    Write-Host ("ALL " + $total + " CHECKS PASSED") -ForegroundColor Green
    exit 0
}
Write-Host ($fail + " of " + $total + " CHECKS FAILED") -ForegroundColor Red
exit 1
