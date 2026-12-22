GET {{base_url}}/healthz
HTTP 200

GET {{base_url}}/items/999
HTTP 404

# 없는 상품에 200을 기대해 실패를 만든다.
GET {{base_url}}/items/999
HTTP 200
