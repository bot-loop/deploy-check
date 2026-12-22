GET {{base_url}}/items
HTTP 200
[Asserts]
duration <= 500
jsonpath "$.total" == 3

GET {{base_url}}/items/999
HTTP 404
