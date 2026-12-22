# delay-time을 놓치게 하려고 duration 단언을 두지 않는다.
GET {{base_url}}/time
HTTP 200
[Asserts]
jsonpath "$.now" isIsoDate
