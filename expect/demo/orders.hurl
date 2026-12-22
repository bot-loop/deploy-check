POST {{base_url}}/orders
{"item_id": 1, "quantity": 2}
HTTP 201
[Asserts]
jsonpath "$.order_id" isString
jsonpath "$.total_price" == 2400
duration < 1000

POST {{base_url}}/orders
{"quantity": 2}
HTTP 422
[Asserts]
jsonpath "$.error" == "item_id_required"
duration < 1000
