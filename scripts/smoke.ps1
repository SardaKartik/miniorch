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
#
# Besides the HTTP routes it also checks:
#   - job phases: the legal path (and the way back to Pending), and the 422 for
#     every move the rules do not allow
#   - version numbers: the version a write carries, and the 409 for a stale one
#   - the real mo-scheduler program: it is built, started for a few seconds, and
#     must give a waiting job a node. This part is skipped (with a message) if Go
#     is not installed, or if the board already holds Pending jobs of your own,
#     because a running scheduler would place those too.
#   - the real mo-agent program: agents are started with short pretend jobs, and a
#     job must go Running and then Succeeded or Failed by itself; a job the board
#     says is Running on an agent that was "restarted" is reported Failed; and the
#     scheduler and an agent together take a job from Pending all the way to
#     Succeeded. Skipped in the same cases as the scheduler part.
#   - the real mo-controller program: two agents, a scheduler and a controller are
#     started, a job starts running on one agent, and that agent is killed. The node
#     must be marked NotReady and the job must be rescued and finished by the OTHER
#     agent. This part runs last, on a clean board, and is skipped (with a message) if
#     the board holds any node of yours or any unfinished job of yours, because a
#     controller would mark your silent nodes NotReady and move your jobs.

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
$jobSched  = New-BodyFile "job-sched.json"  '{"phase":"Scheduled","node":"smoke-node-b"}'
$jobRun    = New-BodyFile "job-run.json"    '{"phase":"Running","node":"smoke-node-b"}'
$jobTypo   = New-BodyFile "job-typo.json"   '{"phase":"Runing"}'
$nodeDown  = New-BodyFile "node-down.json"  '{"phase":"NotReady"}'
$nodeUp    = New-BodyFile "node-up.json"    '{"phase":"Ready"}'
$nodeTypo  = New-BodyFile "node-typo.json"  '{"phase":"Dead"}'

# Bodies for the phase-rule checks. The rules job asks for 999 GPUs, so no scheduler
# (yours, or the one this script starts) can ever place it and change it behind our
# back.
$rulesJob      = New-BodyFile "rules-job.json"      '{"name":"smoke-rules-job","spec":{"image":"pytorch","gpus":999,"priority":1}}'
$rSucceeded    = New-BodyFile "r-succeeded.json"    '{"phase":"Succeeded","node":"smoke-node-b"}'
$rSchedNoNode  = New-BodyFile "r-sched-no-node.json" '{"phase":"Scheduled"}'
$rRunNoNode    = New-BodyFile "r-run-no-node.json"  '{"phase":"Running"}'
$rPendingNode  = New-BodyFile "r-pending-node.json" '{"phase":"Pending","node":"smoke-node-b"}'
$rPending      = New-BodyFile "r-pending.json"      '{"phase":"Pending"}'

# Bodies for the version checks. The version job asks for 999 GPUs so that no
# scheduler (yours, or the one this script starts) can ever place it and change its
# version behind our back. The form claims "version":99 on purpose: it must be ignored.
$verJob    = New-BodyFile "ver-job.json"    '{"name":"smoke-ver-job","version":99,"spec":{"image":"pytorch","gpus":999,"priority":1}}'
$verNone   = New-BodyFile "ver-none.json"   '{"phase":"Scheduled","node":"smoke-node-b"}'
$verOne    = New-BodyFile "ver-one.json"    '{"phase":"Running","node":"smoke-node-b","version":1}'
$verTwo    = New-BodyFile "ver-two.json"    '{"phase":"Running","node":"smoke-node-b","version":2}'
$verZero   = New-BodyFile "ver-zero.json"   '{"phase":"Pending","version":0}'
$verNeg    = New-BodyFile "ver-neg.json"    '{"phase":"Running","version":-1}'
$verText   = New-BodyFile "ver-text.json"   '{"phase":"Running","version":"two"}'
$nodeVer   = New-BodyFile "node-ver.json"   '{"name":"smoke-node-ver","spec":{"gpus":2}}'
$nodeDownV1 = New-BodyFile "node-down-v1.json" '{"phase":"NotReady","version":1}'
$nodeDownV2 = New-BodyFile "node-down-v2.json" '{"phase":"NotReady","version":2}'

# Bodies for the scheduler check. The odd GPU numbers (37 and 1000) make sure that
# only our own smoke node can take the job, never one of your real nodes.
$schedNode = New-BodyFile "sched-node.json" '{"name":"smoke-node-sched","spec":{"gpus":37}}'
$schedJob  = New-BodyFile "sched-job.json"  '{"name":"smoke-sched-job","spec":{"image":"pytorch","gpus":37,"priority":5}}'
$schedBig  = New-BodyFile "sched-big.json"  '{"name":"smoke-sched-big","spec":{"image":"pytorch","gpus":1000,"priority":1}}'

# Bodies for the agent checks. The jobs are handed to an agent's node by hand, the
# way the scheduler would (Pending -> Scheduled on that node). The odd number 41
# (GPUs of the chain node and job) makes sure only our own node can take the job.
$agJobOk     = New-BodyFile "ag-job-ok.json"     '{"name":"smoke-agent-job-ok","spec":{"image":"pytorch","gpus":0,"priority":1}}'
$agJobFail   = New-BodyFile "ag-job-fail.json"   '{"name":"smoke-agent-job-fail","spec":{"image":"pytorch","gpus":0,"priority":1}}'
$agJobLost   = New-BodyFile "ag-job-lost.json"   '{"name":"smoke-agent-job-lost","spec":{"image":"pytorch","gpus":0,"priority":1}}'
$agSchedOk   = New-BodyFile "ag-sched-ok.json"   '{"phase":"Scheduled","node":"smoke-agent-ok"}'
$agSchedFail = New-BodyFile "ag-sched-fail.json" '{"phase":"Scheduled","node":"smoke-agent-fail"}'
$agSchedLost = New-BodyFile "ag-sched-lost.json" '{"phase":"Scheduled","node":"smoke-agent-restart"}'
$agRunLost   = New-BodyFile "ag-run-lost.json"   '{"phase":"Running","node":"smoke-agent-restart"}'
$chainNode   = New-BodyFile "chain-node.json"    '{"name":"smoke-node-chain","spec":{"gpus":41}}'
$chainJob    = New-BodyFile "chain-job.json"     '{"name":"smoke-chain-job","spec":{"image":"pytorch","gpus":41,"priority":5}}'

# Body for the controller check: a job that needs 43 GPUs, so only our own two agents (each
# with 43 GPUs) can take it.
$ctlJob = New-BodyFile "ctl-job.json" '{"name":"smoke-ctl-job","spec":{"image":"pytorch","gpus":43,"priority":5}}'

# Everything this script can create. Remove-SmokeThings deletes all of it (a name that is not
# there is simply a 404, which is fine).
$smokeNodes = "smoke-node-a", "smoke-node-b", "smoke-node-cpu", "smoke-node-ver", "smoke-node-sched",
              "smoke-agent-ok", "smoke-agent-fail", "smoke-agent-restart", "smoke-node-chain",
              "smoke-ctl-1", "smoke-ctl-2"
$smokeJobs  = "smoke-job", "smoke-ver-job", "smoke-rules-job", "smoke-sched-job", "smoke-sched-big",
              "smoke-agent-job-ok", "smoke-agent-job-fail", "smoke-agent-job-lost", "smoke-chain-job",
              "smoke-ctl-job"
function Remove-SmokeThings {
    foreach ($n in $smokeNodes) { Send "DELETE" "/nodes/$n" $null | Out-Null }
    foreach ($j in $smokeJobs)  { Send "DELETE" "/jobs/$j" $null | Out-Null }
}

# Remove leftovers from an earlier run that was interrupted.
Remove-SmokeThings

# Read a whole text file. A file that is missing or EMPTY gives "" (and not $null, which
# would break a later .Trim()): a program that printed nothing is a normal case.
function Read-Text($path) {
    if (-not (Test-Path $path)) { return "" }
    $text = Get-Content $path -Raw
    if ($null -eq $text) { return "" }
    return [string]$text
}

# Keep asking for a path until its reply contains some text, or give up after a
# number of seconds. Used to wait for the scheduler, which works on a timer.
function Wait-For($path, $text, $seconds) {
    $deadline = (Get-Date).AddSeconds($seconds)
    while ((Get-Date) -lt $deadline) {
        $r = Send "GET" $path $null
        if ($r.Body.Contains($text)) { return $r }
        Start-Sleep -Milliseconds 250
    }
    return (Send "GET" $path $null)
}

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
# A job must be scheduled before it can run (see "Job phases" below), so the path
# is Pending -> Scheduled -> Running.
Check "PUT /jobs/smoke-job/status (Scheduled on a node) -> 200" (Send "PUT" "/jobs/smoke-job/status" $jobSched) 200 '"phase":"Scheduled"'
Check "PUT /jobs/smoke-job/status (then Running) -> 200"       (Send "PUT" "/jobs/smoke-job/status" $jobRun) 200 '"phase":"Running"'
Check "  the same phase again is fine, and the spec is kept"    (Send "PUT" "/jobs/smoke-job/status" $jobRun) 200 '"image":"pytorch"'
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

# --- Job phases: the rules ---------------------------------------------------
# A job's phase may only change along these lines:
#
#   Pending -> Scheduled -> Running -> Succeeded / Failed     (the normal way)
#   Scheduled -> Pending, Running -> Pending                  (the controller, when a node dies)
#   Succeeded and Failed are the end.
#
# Scheduled, Running, Succeeded and Failed must name a node; Pending must not.
# A change the rules do not allow is refused with 422 and the reason, and changes
# nothing (not even the version).
Write-Host ""
Write-Host "Job phases: the rules" -ForegroundColor Cyan
Check "POST /jobs (a job for the rules) -> 201, Pending, version 1" (Send "POST" "/jobs" $rulesJob) 201 '"version":1}'
Check "Pending -> Running skips the scheduler -> 422"          (Send "PUT" "/jobs/smoke-rules-job/status" $jobRun) 422 "a Pending job cannot become Running"
Check "Pending -> Succeeded cannot finish without running -> 422" (Send "PUT" "/jobs/smoke-rules-job/status" $rSucceeded) 422 "cannot become Succeeded"
Check "Scheduled with no node -> 422"                          (Send "PUT" "/jobs/smoke-rules-job/status" $rSchedNoNode) 422 "must name its node"
Check "  refused moves changed nothing (still Pending, version 1)" (Send "GET" "/jobs/smoke-rules-job" $null) 200 '"version":1}' "Scheduled"
Check "Pending -> Scheduled on a node -> 200"                   (Send "PUT" "/jobs/smoke-rules-job/status" $jobSched) 200 '"version":2}'
Check "Pending with a node -> 422"                             (Send "PUT" "/jobs/smoke-rules-job/status" $rPendingNode) 422 "has no node yet"
Check "Scheduled -> Succeeded must run first -> 422"           (Send "PUT" "/jobs/smoke-rules-job/status" $rSucceeded) 422 "a Scheduled job cannot become Succeeded"
Check "Scheduled -> Running -> 200"                            (Send "PUT" "/jobs/smoke-rules-job/status" $jobRun) 200 '"version":3}'
Check "Running with no node -> 422"                            (Send "PUT" "/jobs/smoke-rules-job/status" $rRunNoNode) 422 "must name its node"
Check "Running -> Pending (the node died) -> 200, node is gone" (Send "PUT" "/jobs/smoke-rules-job/status" $rPending) 200 '"phase":"Pending"' '"node"'
Check "  and it can be scheduled again -> 200"                 (Send "PUT" "/jobs/smoke-rules-job/status" $jobSched) 200 '"version":5}'
Check "Scheduled -> Running -> 200"                            (Send "PUT" "/jobs/smoke-rules-job/status" $jobRun) 200 '"version":6}'
Check "Running -> Succeeded -> 200"                            (Send "PUT" "/jobs/smoke-rules-job/status" $rSucceeded) 200 '"version":7}'
Check "Succeeded -> Running: a finished job cannot restart -> 422" (Send "PUT" "/jobs/smoke-rules-job/status" $jobRun) 422 "a Succeeded job cannot become Running"
Check "Succeeded -> Pending -> 422"                            (Send "PUT" "/jobs/smoke-rules-job/status" $rPending) 422 "a Succeeded job cannot become Pending"
Check "  the finished job is untouched (Succeeded, version 7)" (Send "GET" "/jobs/smoke-rules-job" $null) 200 '"version":7}' "Pending"
Check "an unknown phase word is still 400, not 422"            (Send "PUT" "/jobs/smoke-rules-job/status" $jobTypo) 400 "status.phase must be one of"
Check "a stale version is 409, not 422"                        (Send "PUT" "/jobs/smoke-rules-job/status" (New-BodyFile "r-stale.json" '{"phase":"Running","node":"smoke-node-b","version":1}')) 409 "changed since you read it"

# --- Version numbers ---------------------------------------------------------
# Every job and node has a version: 1 when created, +1 on every change. A status
# update may carry the version the caller read; if the note has moved on, the
# server answers 409 and changes nothing. 0 or no version means "do not check".
Write-Host ""
Write-Host "Version numbers: jobs" -ForegroundColor Cyan
Check "POST /jobs (form says version 99) -> 201, version is 1 anyway" (Send "POST" "/jobs" $verJob) 201 '"version":1}' '"version":99'
Check "PUT status without a version -> 200, version 2"          (Send "PUT" "/jobs/smoke-ver-job/status" $verNone) 200 '"version":2}'
Check "GET shows version 2"                                     (Send "GET" "/jobs/smoke-ver-job" $null) 200 '"version":2}'
Check "PUT status with the OLD version 1 -> 409"                (Send "PUT" "/jobs/smoke-ver-job/status" $verOne) 409 "changed since you read it"
Check "  the refused update changed nothing (still version 2)"  (Send "GET" "/jobs/smoke-ver-job" $null) 200 '"version":2}' "Running"
Check "PUT status with the current version 2 -> 200, version 3" (Send "PUT" "/jobs/smoke-ver-job/status" $verTwo) 200 '"version":3}'
Check "PUT status with version 0 (do not check) -> 200, version 4" (Send "PUT" "/jobs/smoke-ver-job/status" $verZero) 200 '"version":4}'
Check "PUT status with a negative version -> 400"               (Send "PUT" "/jobs/smoke-ver-job/status" $verNeg) 400 "must not be negative"
Check "PUT status with a text version -> 400"                   (Send "PUT" "/jobs/smoke-ver-job/status" $verText) 400 "invalid JSON"
Check "  refused updates left the version at 4"                 (Send "GET" "/jobs/smoke-ver-job" $null) 200 '"version":4}'
Check "PUT status with a version on a missing job -> 404, not 409" (Send "PUT" "/jobs/smoke-nope/status" $verTwo) 404 "job not found"
Check "GET /jobs lists the version too"                         (Send "GET" "/jobs" $null) 200 '"version":4}'

Write-Host ""
Write-Host "Version numbers: nodes" -ForegroundColor Cyan
Check "POST /nodes -> 201, version 1"                           (Send "POST" "/nodes" $nodeVer) 201 '"version":1}'
Check "a heartbeat is a change: version 2"                     (Send "POST" "/nodes/smoke-node-ver/heartbeat" $null) 200 '"version":2}'
Check "PUT node status with the OLD version 1 -> 409"           (Send "PUT" "/nodes/smoke-node-ver/status" $nodeDownV1) 409 "changed since you read it"
Check "  the node was not marked NotReady"                      (Send "GET" "/nodes/smoke-node-ver" $null) 200 '"version":2}' "NotReady"
Check "PUT node status with the current version 2 -> 200, version 3" (Send "PUT" "/nodes/smoke-node-ver/status" $nodeDownV2) 200 '"version":3}'
Check "PUT node status without a version -> 200, version 4"     (Send "PUT" "/nodes/smoke-node-ver/status" $nodeUp) 200 '"version":4}'

# --- The scheduler, for real -------------------------------------------------
# The scheduler is a separate program. We build it, start it for a few seconds
# against this server, and check that it gives a waiting job a node.
Write-Host ""
Write-Host "Scheduler (the real mo-scheduler program)" -ForegroundColor Cyan

$goCmd = Get-Command go -ErrorAction SilentlyContinue
$others = @()
$boardJobs = Send "GET" "/jobs" $null
if ($boardJobs.Body) {
    $others = @(($boardJobs.Body | ConvertFrom-Json) | Where-Object {
        $_.status.phase -eq "Pending" -and -not $_.status.node -and $_.name -notlike "smoke-*"
    })
}

if (-not $goCmd) {
    Write-Host "SKIP  Go is not installed, so the scheduler cannot be built" -ForegroundColor Yellow
} elseif ($others.Count -gt 0) {
    Write-Host ("SKIP  the board has " + $others.Count + " Pending job(s) of your own; a running scheduler would place them too") -ForegroundColor Yellow
} else {
    $repoRoot  = Split-Path -Parent $PSScriptRoot
    $schedExe  = Join-Path $tmp "mo-scheduler.exe"
    $schedOut  = Join-Path $tmp "scheduler-out.txt"
    $schedErr  = Join-Path $tmp "scheduler-err.txt"

    Push-Location $repoRoot
    & go build -o $schedExe ./cmd/mo-scheduler
    $built = ($LASTEXITCODE -eq 0)
    Pop-Location
    Assert "go build ./cmd/mo-scheduler" $built

    if ($built) {
        Check "register a 37-GPU node for the scheduler to use"      (Send "POST" "/nodes" $schedNode) 201 '"phase":"Ready"'
        Check "create a job that needs 37 GPUs"                       (Send "POST" "/jobs" $schedJob) 201 '"phase":"Pending"'
        Check "create a job that needs 1000 GPUs (fits nowhere)"      (Send "POST" "/jobs" $schedBig) 201 '"phase":"Pending"'

        $proc = Start-Process -FilePath $schedExe -ArgumentList @("--server", $BaseUrl, "--interval", "500ms") `
            -PassThru -WindowStyle Hidden -RedirectStandardOutput $schedOut -RedirectStandardError $schedErr
        try {
            $placed = Wait-For "/jobs/smoke-sched-job" '"phase":"Scheduled"' 10
            Check "the scheduler gave the job our node"               $placed 200 '"node":"smoke-node-sched"'
            Check "  placing it was one change: version 2"            (Send "GET" "/jobs/smoke-sched-job" $null) 200 '"version":2}'

            Start-Sleep -Milliseconds 1500
            Check "  the scheduler leaves a placed job alone (still version 2)" (Send "GET" "/jobs/smoke-sched-job" $null) 200 '"version":2}'
            Check "a job that fits nowhere stays Pending, with no node"          (Send "GET" "/jobs/smoke-sched-big" $null) 200 '"phase":"Pending"' '"node"'
        } finally {
            Stop-Process -Id $proc.Id -Force -ErrorAction SilentlyContinue
        }

        $schedText = ""
        if (Test-Path $schedOut) { $schedText = [string](Get-Content $schedOut -Raw) }
        Assert "the scheduler printed that it placed the job" ($schedText.Contains('scheduled job "smoke-sched-job" on node "smoke-node-sched"'))
    }
}

# --- The agent, for real -----------------------------------------------------
# The agent registers its machine, sends heartbeats, and looks after the jobs given to
# it. There is no real job to run yet, so each job is pretended: it takes a few seconds
# and then ends Succeeded or Failed. Here the fail rate is 0 (always succeeds) or 1
# (always fails), so every check is exact.
Write-Host ""
Write-Host "Agent (the real mo-agent program)" -ForegroundColor Cyan

if (-not $goCmd) {
    Write-Host "SKIP  Go is not installed, so the agent cannot be built" -ForegroundColor Yellow
} elseif ($others.Count -gt 0) {
    Write-Host ("SKIP  the board has " + $others.Count + " Pending job(s) of your own; the agents register nodes that a scheduler could fill") -ForegroundColor Yellow
} else {
    $repoRoot   = Split-Path -Parent $PSScriptRoot
    $agentExe   = Join-Path $tmp "mo-agent.exe"

    Push-Location $repoRoot
    & go build -o $agentExe ./cmd/mo-agent
    $builtAgent = ($LASTEXITCODE -eq 0)
    Pop-Location
    Assert "go build ./cmd/mo-agent" $builtAgent

    # The chain check also needs the scheduler. The scheduler part above already built it,
    # so reuse that one, and build it only if it is not there.
    $chainSched = Join-Path $tmp "mo-scheduler.exe"
    if (-not (Test-Path $chainSched)) {
        Push-Location $repoRoot
        & go build -o $chainSched ./cmd/mo-scheduler
        Pop-Location
    }
    $builtSched = (Test-Path $chainSched)

    # Start one agent with short clocks. Its messages go to two files we read afterwards.
    function Start-Agent($name, $gpus, $failRate, $outFile, $errFile) {
        return Start-Process -FilePath $agentExe -PassThru -WindowStyle Hidden `
            -RedirectStandardOutput $outFile -RedirectStandardError $errFile `
            -ArgumentList @("--name", $name, "--gpus", "$gpus", "--server", $BaseUrl,
                            "--interval", "500ms", "--job-interval", "200ms",
                            "--job-duration", "3s", "--fail-rate", "$failRate", "--seed", "1")
    }

    if ($builtAgent) {
        $okOut   = Join-Path $tmp "agent-ok-out.txt";   $okErr   = Join-Path $tmp "agent-ok-err.txt"
        $failOut = Join-Path $tmp "agent-fail-out.txt"; $failErr = Join-Path $tmp "agent-fail-err.txt"
        $rsOut   = Join-Path $tmp "agent-rs-out.txt";   $rsErr   = Join-Path $tmp "agent-rs-err.txt"
        $procs = @()
        try {
            # The restart case: the board says Running on a node whose agent has not started yet,
            # so when it starts it knows nothing about the job. This job has to be on the board
            # BEFORE that agent starts.
            Check "create a job that the board says is Running on a node with no agent yet" (Send "POST" "/jobs" $agJobLost) 201 '"version":1}'
            Check "  Pending -> Scheduled"                                  (Send "PUT" "/jobs/smoke-agent-job-lost/status" $agSchedLost) 200 '"version":2}'
            Check "  Scheduled -> Running"                                  (Send "PUT" "/jobs/smoke-agent-job-lost/status" $agRunLost) 200 '"version":3}'

            $procs += Start-Agent "smoke-agent-ok"      1 0 $okOut $okErr
            $procs += Start-Agent "smoke-agent-fail"    1 1 $failOut $failErr
            $procs += Start-Agent "smoke-agent-restart" 1 0 $rsOut $rsErr

            # Wait until the agents are up BEFORE handing out the other two jobs. Starting a
            # program can take a while on a busy machine, and a job that is handed out first
            # could be finished before we ever look at it.
            $okReady = Wait-For "/nodes/smoke-agent-ok" '"phase":"Ready"' 20
            Check "the agents registered their nodes, and they are Ready"  $okReady 200 '"phase":"Ready"'
            Check "  the second one too"                                    (Wait-For "/nodes/smoke-agent-fail" '"phase":"Ready"' 20) 200 '"phase":"Ready"'

            # Two jobs handed to two agent nodes, the way the scheduler would.
            Check "create a job for the agent that always succeeds"        (Send "POST" "/jobs" $agJobOk) 201 '"phase":"Pending"'
            Check "  hand it to that agent's node (as the scheduler would)" (Send "PUT" "/jobs/smoke-agent-job-ok/status" $agSchedOk) 200 '"version":2}'
            Check "create a job for the agent that always fails"           (Send "POST" "/jobs" $agJobFail) 201 '"phase":"Pending"'
            Check "  hand it to that agent's node"                          (Send "PUT" "/jobs/smoke-agent-job-fail/status" $agSchedFail) 200 '"version":2}'

            # The job that should succeed: Scheduled -> Running -> Succeeded, by itself.
            $running = Wait-For "/jobs/smoke-agent-job-ok" '"phase":"Running"' 10
            Check "the agent claims its job: Running, version 3"            $running 200 '"version":3}'
            $done = Wait-For "/jobs/smoke-agent-job-ok" '"phase":"Succeeded"' 15
            Check "  a few seconds later it is Succeeded, version 4"        $done 200 '"version":4}'
            Check "  and it still names its node"                           (Send "GET" "/jobs/smoke-agent-job-ok" $null) 200 '"node":"smoke-agent-ok"'

            # The job that should fail.
            $failed = Wait-For "/jobs/smoke-agent-job-fail" '"phase":"Failed"' 15
            Check "a job on the agent with fail rate 1 ends Failed, version 4" $failed 200 '"version":4}'

            # The restarted agent reports the job it lost as Failed.
            $lost = Wait-For "/jobs/smoke-agent-job-lost" '"phase":"Failed"' 15
            Check "a job the board says is Running here, but the agent knows nothing about, is reported Failed" $lost 200 '"version":4}'

            # The node itself: registered by the agent, and heartbeating the whole time.
            Check "heartbeats kept flowing while the job ran (the node's version moved on)" (Send "GET" "/nodes/smoke-agent-ok" $null) 200 '"lastHeartbeat"' '"version":1}'
        } finally {
            foreach ($p in $procs) { Stop-Process -Id $p.Id -Force -ErrorAction SilentlyContinue }
        }
        Start-Sleep -Milliseconds 300

        # What the agents said.
        $okText   = Read-Text $okOut
        $failText = Read-Text $failOut
        $rsText   = Read-Text $rsOut
        $okWarn   = Read-Text $okErr
        Assert "the agent printed that it claimed and then reported its job" ($okText.Contains('claimed job "smoke-agent-job-ok"') -and $okText.Contains('reported job "smoke-agent-job-ok" as Succeeded'))
        Assert "the failing agent printed that it reported Failed"           ($failText.Contains('reported job "smoke-agent-job-fail" as Failed'))
        Assert "the restarted agent printed that it reported the lost job Failed" ($rsText.Contains('reported job "smoke-agent-job-lost" as Failed'))
        Assert "a normal run printed no warnings"                            ($okWarn.Trim() -eq "")

        # The whole chain: you create a job; the scheduler gives it a node; the agent runs it.
        if ($builtSched) {
            $chOut = Join-Path $tmp "chain-agent-out.txt"; $chErr = Join-Path $tmp "chain-agent-err.txt"
            $scOut = Join-Path $tmp "chain-sched-out.txt"; $scErr = Join-Path $tmp "chain-sched-err.txt"
            $procs = @()
            try {
                Check "register a 41-GPU node for the whole chain"          (Send "POST" "/nodes" $chainNode) 201 '"phase":"Ready"'
                Check "create a job that needs 41 GPUs"                     (Send "POST" "/jobs" $chainJob) 201 '"version":1}'
                $procs += Start-Process -FilePath $chainSched -PassThru -WindowStyle Hidden `
                    -RedirectStandardOutput $scOut -RedirectStandardError $scErr `
                    -ArgumentList @("--server", $BaseUrl, "--interval", "300ms")
                $procs += Start-Agent "smoke-node-chain" 41 0 $chOut $chErr

                $chain = Wait-For "/jobs/smoke-chain-job" '"phase":"Succeeded"' 20
                Check "the scheduler and the agent together took the job from Pending to Succeeded" $chain 200 '"phase":"Succeeded"'
                Check "  on the chain node, after exactly three changes (version 4)" (Send "GET" "/jobs/smoke-chain-job" $null) 200 '"node":"smoke-node-chain"'
                Check "  version 4: Scheduled, Running, Succeeded"           (Send "GET" "/jobs/smoke-chain-job" $null) 200 '"version":4}'
            } finally {
                foreach ($p in $procs) { Stop-Process -Id $p.Id -Force -ErrorAction SilentlyContinue }
            }
        }
    }
}

# --- Jobs: delete ------------------------------------------------------------
Write-Host ""
Write-Host "Jobs: delete" -ForegroundColor Cyan
Check "DELETE /jobs/smoke-job -> 204"                       (Send "DELETE" "/jobs/smoke-job" $null) 204
Check "DELETE /jobs/smoke-job (again) -> 404"               (Send "DELETE" "/jobs/smoke-job" $null) 404 "job not found"

# --- The controller, for real ------------------------------------------------
# The controller watches the heartbeats. A node that has been silent for too long is marked
# NotReady, and the jobs it held are sent back to Pending, so the scheduler can give them to
# a healthy node. This is the payoff: two real agents, a real scheduler and a real
# controller, and we pull the plug on the agent that is running a job.
#
# It runs last, on a clean board: the controller and the scheduler would otherwise act on
# the leftovers of the checks above.
Write-Host ""
Write-Host "Controller (the real mo-controller program)" -ForegroundColor Cyan

if (-not $goCmd) {
    Write-Host "SKIP  Go is not installed, so the controller cannot be built" -ForegroundColor Yellow
} else {
    Remove-SmokeThings   # a clean stage: only our own nodes and jobs may be on the board

    # The controller marks ANY silent node NotReady and the scheduler moves waiting jobs, so
    # never do this on a board that holds anything of yours.
    $nodeReply = Send "GET" "/nodes" $null
    $jobReply  = Send "GET" "/jobs" $null
    $yourNodes = @()
    $yourJobs  = @()
    if ($nodeReply.Body) {
        $yourNodes = @(($nodeReply.Body | ConvertFrom-Json) | Where-Object { $_.name -notlike "smoke-*" })
    }
    if ($jobReply.Body) {
        $yourJobs = @(($jobReply.Body | ConvertFrom-Json) | Where-Object {
            $_.name -notlike "smoke-*" -and $_.status.phase -in @("Pending", "Scheduled", "Running")
        })
    }

    if ($yourNodes.Count -gt 0 -or $yourJobs.Count -gt 0) {
        Write-Host ("SKIP  the board holds " + $yourNodes.Count + " node(s) and " + $yourJobs.Count + " unfinished job(s) of your own; a controller would mark your silent nodes NotReady and move your jobs") -ForegroundColor Yellow
    } else {
        $repoRoot = Split-Path -Parent $PSScriptRoot

        # Build a program into the temp folder, unless an earlier check already did.
        function Get-Exe($name) {
            $exe = Join-Path $tmp ("$name.exe")
            if (-not (Test-Path $exe)) {
                Push-Location $repoRoot
                & go build -o $exe "./cmd/$name"
                Pop-Location
            }
            if (Test-Path $exe) { return $exe }
            return $null
        }
        $ctlExe = Get-Exe "mo-controller"
        $agExe  = Get-Exe "mo-agent"
        $schExe = Get-Exe "mo-scheduler"
        Assert "go build ./cmd/mo-controller" ($null -ne $ctlExe)

        if ($ctlExe -and $agExe -and $schExe) {
            # One agent with short clocks and 43 GPUs. Its jobs take 5 seconds and always succeed.
            function Start-CtlAgent($name, $outFile, $errFile) {
                return Start-Process -FilePath $agExe -PassThru -WindowStyle Hidden `
                    -RedirectStandardOutput $outFile -RedirectStandardError $errFile `
                    -ArgumentList @("--name", $name, "--gpus", "43", "--server", $BaseUrl,
                                    "--interval", "500ms", "--job-interval", "200ms",
                                    "--job-duration", "5s", "--fail-rate", "0", "--seed", "1")
            }

            $ctlOut = Join-Path $tmp "controller-out.txt"; $ctlErr = Join-Path $tmp "controller-err.txt"
            $procs = @()
            $agentProc = @{}
            $victim = ""
            $other = ""
            try {
                # The scheduler gives waiting jobs a node. The controller waits for 4 seconds of
                # silence (four times the agents' heartbeat) before it calls a node dead.
                $procs += Start-Process -FilePath $schExe -PassThru -WindowStyle Hidden `
                    -RedirectStandardOutput (Join-Path $tmp "ctl-sched-out.txt") -RedirectStandardError (Join-Path $tmp "ctl-sched-err.txt") `
                    -ArgumentList @("--server", $BaseUrl, "--interval", "300ms")
                $procs += Start-Process -FilePath $ctlExe -PassThru -WindowStyle Hidden `
                    -RedirectStandardOutput $ctlOut -RedirectStandardError $ctlErr `
                    -ArgumentList @("--server", $BaseUrl, "--interval", "300ms", "--node-timeout", "4s")
                foreach ($name in "smoke-ctl-1", "smoke-ctl-2") {
                    $p = Start-CtlAgent $name (Join-Path $tmp "$name-out.txt") (Join-Path $tmp "$name-err.txt")
                    $agentProc[$name] = $p
                    $procs += $p
                }

                $ready = Wait-For "/nodes/smoke-ctl-2" '"phase":"Ready"' 10
                Check "both agents registered their nodes, and they are Ready"  $ready 200 '"phase":"Ready"'
                Check "  the other one too"                                      (Send "GET" "/nodes/smoke-ctl-1" $null) 200 '"phase":"Ready"'

                # A job that needs 43 GPUs. Whichever agent gets it runs it (for 5 seconds).
                Check "create a job that needs 43 GPUs"                          (Send "POST" "/jobs" $ctlJob) 201 '"version":1}'
                $running = Wait-For "/jobs/smoke-ctl-job" '"phase":"Running"' 15
                Check "the scheduler and an agent start it: Running"             $running 200 '"phase":"Running"'
                $victim = [string](($running.Body | ConvertFrom-Json).status.node)
                Assert "  it is running on one of the two agents"                ($victim -eq "smoke-ctl-1" -or $victim -eq "smoke-ctl-2")
                if ($victim -eq "smoke-ctl-1") { $other = "smoke-ctl-2" } else { $other = "smoke-ctl-1" }

                # Pull the plug on the machine that is running the job.
                if ($agentProc.ContainsKey($victim)) { Stop-Process -Id $agentProc[$victim].Id -Force -ErrorAction SilentlyContinue }

                # The controller notices the silence and marks the node NotReady...
                $dead = Wait-For "/nodes/$victim" '"phase":"NotReady"' 20
                Check "the controller marks the silent node NotReady"            $dead 200 '"phase":"NotReady"'

                # ...takes the job back, the scheduler gives it to the other agent, and it finishes there.
                $done = Wait-For "/jobs/smoke-ctl-job" '"phase":"Succeeded"' 30
                Check "the job was rescued and finished: Succeeded"              $done 200 '"phase":"Succeeded"'
                Check "  on the OTHER agent"                                     $done 200 ('"node":"' + $other + '"')
                Check "  after seven changes (version 7): scheduled, running, sent back, scheduled, running, succeeded" $done 200 '"version":7}'
                Check "the node that kept waving is still Ready"                 (Send "GET" "/nodes/$other" $null) 200 '"phase":"Ready"'
                Check "the silent node stays NotReady"                           (Send "GET" "/nodes/$victim" $null) 200 '"phase":"NotReady"'
            } finally {
                foreach ($p in $procs) { Stop-Process -Id $p.Id -Force -ErrorAction SilentlyContinue }
            }
            Start-Sleep -Milliseconds 300

            # What the controller said.
            $ctlText = Read-Text $ctlOut
            $ctlWarn = Read-Text $ctlErr
            Assert "the controller printed that it marked the dead node NotReady"  ($victim -ne "" -and $ctlText.Contains("marked node $victim NotReady"))
            Assert "  and that it sent the job back to Pending"                    ($ctlText.Contains('sent job "smoke-ctl-job" back to Pending'))
            Assert "it never touched the healthy node"                             ($other -ne "" -and -not $ctlText.Contains("marked node $other"))
            Assert "it printed no refused or failed update"                        (-not $ctlWarn.Contains("refused") -and -not $ctlWarn.Contains("cannot update"))
        }
    }
}

# --- Clean up what is left ---------------------------------------------------
Remove-SmokeThings
Remove-Item -Recurse -Force $tmp

# --- Result ------------------------------------------------------------------
Write-Host ""
$total = $pass + $fail
if ($fail -eq 0) {
    Write-Host ("ALL " + $total + " CHECKS PASSED") -ForegroundColor Green
    exit 0
}
Write-Host ("$fail of $total CHECKS FAILED") -ForegroundColor Red
exit 1
