# 실행마다 빈 DB를 받으므로 주문 1건을 넣으면 total은 1이다.
POST {{base_url}}/orders
{"item_id": 1, "quantity": 2}
HTTP 201

GET {{base_url}}/orders
HTTP 200
[Asserts]
jsonpath "$.total" == 1

POST {{base_url}}/orders
{"quantity": 2}
HTTP 422
