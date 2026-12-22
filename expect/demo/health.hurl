GET {{base_url}}/healthz
HTTP 200
[Asserts]
header "X-Demo-Version" exists
jsonpath "$.status" == "ok"
duration < 1000
