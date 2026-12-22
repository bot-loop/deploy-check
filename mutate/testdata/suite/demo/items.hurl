GET {{base_url}}/items
HTTP 200
[Asserts]
jsonpath "$.total" == 3
duration < 1000

GET {{base_url}}/items/1
HTTP 200
[Asserts]
jsonpath "$.price" isInteger
duration < 1000

GET {{base_url}}/items/999
HTTP 404
[Asserts]
jsonpath "$.error" == "not_found"
duration < 1000
