GET {{base_url}}/items/999
HTTP 404

GET {{base_url}}/items
HTTP 200
[Asserts]
duration < 1000
jsonpath "$.total" == 3
