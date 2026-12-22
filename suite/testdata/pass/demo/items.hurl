# 통과 예시. 허용하는 문법을 한 번씩 쓴다.
GET {{base_url}}/items
Accept: application/json # 주석
[Query]
page_size: 3
[Options]
location: true
max-redirs: 2
HTTP/1.1 200
Content-Type: application/json
[Captures]
first_id: jsonpath "$.items[0].id"
[Asserts]
jsonpath "$.total" == 3 # 주석
body matches /#[0-9]*/

POST {{base_url}}/orders
[Options]
compressed: true
delay: 10
{
  "item_id": 1,
  "quantity": [2]
}
HTTP 422
{"error": "item_id_required"}
