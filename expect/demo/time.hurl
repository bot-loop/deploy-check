GET {{base_url}}/time
HTTP 200
[Asserts]
jsonpath "$.now" isIsoDate
duration < 1000
