param(
    [switch]$Check,
    [ValidateSet('+','127.0.0.1')]
    [string]$ListenAddress = '+',
    [ValidateRange(1024,65535)]
    [int]$Port = 8080
)

$ErrorActionPreference = 'Stop'
$version = $env:NT_FIXTURE_VERSION
if ($version -notin 'v1','v2') { throw 'Expected image version v1 or v2.' }
if ($Check) {
    $client = [Net.WebClient]::new()
    try {
        $client.Proxy = $null
        if ($client.DownloadString("http://127.0.0.1:$Port/version") -cne $version) { exit 1 }
    } finally {
        $client.Dispose()
    }
    exit 0
}

$listener = [Net.HttpListener]::new()
$listener.Prefixes.Add("http://${ListenAddress}:$Port/")
try {
    $listener.Start()
    while ($listener.IsListening) {
        $request = $listener.GetContext()
        $response = $request.Response
        try {
            if ($request.Request.HttpMethod -ceq 'GET' -and $request.Request.RawUrl -ceq '/version') {
                $content = [Text.Encoding]::ASCII.GetBytes($version)
                $response.ContentType = 'text/plain'
                $response.ContentLength64 = $content.Length
                $response.OutputStream.Write($content, 0, $content.Length)
            } else {
                $response.StatusCode = 404
            }
        } finally {
            $response.Close()
        }
    }
} finally {
    $listener.Close()
}
