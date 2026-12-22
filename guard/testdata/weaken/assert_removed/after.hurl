GET {{base_url}}/items
HTTP 200
[Asserts]
jsonpath "$.total" exists
jsonpath "$.items" count == 3
