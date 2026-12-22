# 설명
GET {{base_url}}/items
HTTP 200
[Asserts]
# 개수
jsonpath "$.total" == 3 # 셋
