GET {{base_url}}/items
HTTP 200
[Asserts]
jsonpath "$.total" == 3
duration < 1000

GET {{base_url}}/items/999
HTTP 404
