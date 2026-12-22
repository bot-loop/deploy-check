GET {{base_url}}/items
HTTP 200
[Asserts]
jsonpath "$.total" == 3
jsonpath "$.items" count == 3
