# 보고 형식

다음 단계 저장소와 사람이 읽는 배포 확인 결과의 형식이다. [`report.json` 예시](examples/report.json)는 이 문서의 필드를 담는다.

```sh
deploycheck report [--out out] [--require-compare]
```

`<out>`의 파일을 읽어 `<out>/report.json`(권한 0600)을 쓴다. 확인을 새로 실행하지 않고 span도 남기지 않는다.

## 파일 목록

| 파일 | 만드는 명령 | `report.json`에서의 자리 |
|---|---|---|
| `result.json` | `run`, `job`, `isolated`, `handle` | `expect`(필수) |
| `compare.json` | `compare` | `compare` |
| `suspects.json` | `suspects`, `handle` | `suspects` |
| `notes.json`, `notes.md` | `notes`, `summarize` | `notes` |
| `report.json` | `report` | |
| `spans.jsonl` | `report`를 뺀 실행 명령 | 싣지 않음 |

- `result.json` 외의 파일이 없으면 그 자리는 `null`. `notes.json`이 있는데 `notes.md`가 없으면 입력 오류
- 모든 파일의 `schema_version`은 1이고 `service`, `target_version`은 `result.json`과 같아야 함
- `result.json`의 `verdict`가 `fail`이 아닌데 `suspects.json`이 있으면 입력 오류. 앞 실행이 남긴 파일임
- 모르는 필드, 다른 `schema_version`, JSON 값 뒤에 붙은 내용은 거부함
- `handle`의 결과는 서비스마다 `<out>/<service>/`에 있으므로 `--out`에 그 디렉터리를 줌

## 판정

| 필드 | 타입 | 뜻 |
|---|---|---|
| `schema_version` | 정수 | 1 |
| `service` | 문자열 | 대상 서비스 |
| `target_version` | 문자열 | 확인한 버전 |
| `verdict` | 문자열 | `pass`, `fail`, `undecidable` |
| `reason` | 문자열, 없으면 생략 | 전체 판정이 `undecidable`일 때의 이유 |
| `expect` | 객체 | 「기대값 결과」 |
| `compare` | 객체 또는 `null` | 「3자 비교」 |
| `suspects` | 객체 또는 `null` | 「알림 대상」 |
| `notes` | 객체 또는 `null` | 「노트 링크」 |

전체 판정은 위에서부터 먼저 맞는 조건을 쓴다.

| 조건 | `verdict` | `reason` |
|---|---|---|
| 기대값이나 비교에 `fail`이 있음 | `fail` | 없음 |
| 기대값이 `undecidable` | `undecidable` | `expect.reason` |
| 비교가 `undecidable` | `undecidable` | `compare.reason` |
| `--require-compare`인데 `compare.json`이 없음 | `undecidable` | `compare_missing` |
| 그 밖 | `pass` | 없음 |

- 비교 결과가 없고 `--require-compare`도 없으면 기대값의 판정만 씀
- `suspects`와 `notes`는 판정에 영향을 주지 않음

### 이유 코드

| 코드 | 나타나는 곳 | 조건 |
|---|---|---|
| `tool_missing` | 기대값 | Hurl을 찾지 못함 |
| `tool_version` | 기대값 | Hurl 버전이 8.1.0이 아님 |
| `tool_exit` | 기대값 | Hurl이 예상 밖의 종료 코드나 신호로 끝남 |
| `cancelled` | 기대값, 비교 | 호출한 쪽의 취소나 기한 만료 |
| `timeout` | 기대값, 비교 | 실행 상한 초과 |
| `report_missing` | 기대값 | Hurl 보고가 없음 |
| `report_invalid` | 기대값 | Hurl 보고를 읽지 못함 |
| `report_mismatch` | 기대값 | Hurl 보고가 실행한 파일이나 종료 코드와 어긋남 |
| `runtime_error` | 기대값 | 단언 실패 없이 요청이 실패함(연결 실패 등) |
| `no_assert` | 기대값 | 요청이 없거나 단언 없는 요청이 있음 |
| `entries_missing` | 기대값 | 실행한 요청 수가 파일에 적힌 수와 다름 |
| `version_mismatch` | 기대값 | 대상이 기대한 버전으로 응답하지 않음 |
| `job_create` | 기대값 | 확인 Job을 만들지 못함 |
| `job_api` | 기대값 | Job이나 Pod을 읽지 못함 |
| `job_timeout` | 기대값 | Job이 상한 안에 끝나지 않음 |
| `job_pod` | 기대값 | 확인 Pod이 정상으로 실행되지 않음 |
| `job_result` | 기대값 | Pod 로그의 결과 줄이 없거나 요청한 실행과 다름, 판정이나 이유가 정해진 값이 아님 |
| `db_create` | 기대값 | 실행별 DB를 만들지 못함 |
| `target_start` | 기대값 | 대상 프로그램이 뜨지 않음 |
| `target_exit` | 기대값 | 대상 프로그램이 확인 중에 끝남 |
| `request_error` | 비교 | 요청 연결 실패, 시간 초과, 본문 읽기 실패 |
| `baseline_unstable` | 비교 | 기존 둘의 상태 코드가 다름 |
| `response_limit` | 비교 | 응답 본문이나 사실의 상한 초과 |
| `no_comparable` | 비교 | 잡음을 빼면 비교할 본문 값이 없음 |
| `log_empty` | 비교(로그) | 종류가 하나도 없는 로그 파일이 있음 |
| `log_rotated` | 비교(로그) | 로그 파일이 줄었거나 바뀜 |
| `log_unreadable` | 비교(로그) | 로그 파일을 읽지 못함 |
| `log_limit` | 비교(로그) | 로그 양이나 종류 수의 상한 초과 |
| `no_previous_pass` | 알림 대상 | 이전 통과 버전이 없음 |
| `range_not_ahead` | 알림 대상, 노트 | 새 ref가 이전 ref의 뒤가 아님 |
| `range_limit` | 알림 대상, 노트 | 커밋 500개 초과 |
| `github_api` | 알림 대상, 노트 | GitHub API 오류, 응답 잘림, 요청 제한 |
| `ref_invalid` | 알림 대상 | 이전이나 새 버전이 커밋·태그 이름이 아님(다이제스트 등) |
| `summary_empty` | 요약 | 근거가 있는 문장이 없음 |
| `compare_missing` | 전체 판정 | 요구한 비교 결과가 없음 |

- 노트의 `range_not_ahead`, `range_limit`, `github_api`와 요약의 `summary_empty`는 `spans.jsonl`과 화면에만 남고 `report.json`에는 없음

### 종료 코드

| 코드 | `report` 명령에서의 뜻 |
|---|---|
| 0 | 전체 판정 `pass` |
| 1 | 전체 판정 `fail` |
| 2 | 인자 오류, 파일 읽기와 대조 오류. `report.json`을 남기지 않음 |
| 3 | 전체 판정 `undecidable` |
| 4 | `report.json`을 저장하지 못함 |

## 기대값 결과

`expect`는 `result.json` 그대로다.

| 필드 | 타입 | 뜻 |
|---|---|---|
| `schema_version` | 정수 | 1 |
| `service` | 문자열 | 대상 서비스 |
| `target` | 문자열 | 요청을 보낸 주소 |
| `target_version` | 문자열 | 호출한 쪽이 준 버전 |
| `suite_digest` | 문자열 | 기대값 파일의 `sha256:<hex>` |
| `expected_source` | 문자열 | `meta.yaml`의 값 |
| `hurl_version` | 문자열 | 실행한 Hurl 버전. 못 읽었으면 빈 문자열 |
| `started_at`, `finished_at` | RFC 3339 | 실행 시각 |
| `verdict` | 문자열 | `pass`, `fail`, `undecidable` |
| `reason` | 문자열, 없으면 생략 | `undecidable`의 이유 |
| `detail` | 문자열, 없으면 생략 | 판정 불가의 원인 문구 |
| `files` | 배열 | 파일별 판정 |
| `files[].name` | 문자열 | `.hurl` 파일 이름 |
| `files[].verdict`, `files[].reason` | 문자열 | 파일의 판정과 이유(이유는 없으면 생략) |
| `files[].requests` | 정수 | 실행한 요청 수 |
| `files[].declared_requests` | 정수 | 파일에 적힌 요청 수 |
| `files[].asserts` | 정수 | 평가한 단언 수 |
| `files[].failures` | 배열, 없으면 생략 | 실패한 단언 |
| `files[].failures[].request` | 정수 | 파일 안의 요청 순서(1부터) |
| `files[].failures[].line` | 정수 | `.hurl`의 줄 번호 |
| `files[].failures[].message` | 문자열 | Hurl의 실패 문구 |
| `run_id` | 문자열, 없으면 생략 | 실행 id |
| `version_checked` | bool | 대상의 응답에서 버전을 확인함 |
| `cleanup_error` | 문자열, 없으면 생략 | Job이나 DB를 지우지 못한 이유 |
| `image_digest` | 문자열, 없으면 생략 | 설정 저장소에서 읽은 `sha256:<hex>` |
| `config_sha` | 문자열, 없으면 생략 | 확인을 시작시킨 설정 저장소 커밋 |

## 3자 비교

`compare`는 `compare.json` 그대로다. 기존 버전 둘(primary, secondary)이 서로 다른 부분은 잡음이고, 둘이 같은데 새 버전(candidate)만 다른 부분은 차이다. 잡음은 판정에서 빠진다.

| 필드 | 타입 | 뜻 |
|---|---|---|
| `schema_version` | 정수 | 1 |
| `service`, `target_version` | 문자열 | 대상 |
| `requests_digest` | 문자열 | 요청 파일의 `sha256:<hex>` |
| `repeat` | 정수 | 요청을 보낸 횟수 |
| `started_at`, `finished_at` | RFC 3339 | 실행 시각 |
| `verdict` | 문자열 | 응답과 로그를 합친 판정 |
| `reason` | 문자열, 없으면 생략 | 첫 판정 불가 요청의 이유, 없으면 로그의 이유 |
| `requests` | 배열 | 요청별 판정 |
| `requests[].name`, `.method`, `.path` | 문자열 | 요청 |
| `requests[].verdict`, `.reason` | 문자열 | 요청의 판정과 이유(이유는 없으면 생략) |
| `requests[].cause` | 문자열, 없으면 생략 | `request_error`의 원인. `connection_refused`, `dns`, `tls`, `timeout`, `body_read`, `other` |
| `requests[].compared` | 정수 | 잡음이 아닌 사실의 수 |
| `requests[].noise` | 문자열 배열 | 잡음인 필드와 부분(`body:/now value`) |
| `requests[].differences` | 배열 | 차이 |
| `requests[].differences[].field` | 문자열 | `status`, `content-type`, `body`, `body:<JSON Pointer>` |
| `requests[].differences[].part` | 문자열 | `type`, `value` |
| `requests[].differences[].seen` | 정수 | 반복 가운데 차이가 나온 횟수 |
| `requests[].differences[].primary`, `.secondary`, `.candidate` | 문자열 | 세 값. 200자까지 |
| `logs` | 객체, 로그를 비교하지 않았으면 생략 | 로그 종류 비교 |
| `logs.field` | 문자열 | 종류를 담은 로그 필드 |
| `logs.verdict`, `logs.reason` | 문자열 | 로그의 판정과 이유(이유는 없으면 생략) |
| `logs.missing` | 문자열 배열 | 기존 둘에는 있고 새 버전에 없는 종류. 실패 |
| `logs.added` | 문자열 배열 | 새 버전에만 있는 종류. 보고만 함 |
| `logs.noise` | 문자열 배열 | 기존 둘 가운데 한쪽에만 있는 종류 |
| `logs.unparsed.primary`, `.secondary`, `.candidate` | 정수 | 종류를 읽지 못한 줄 수 |

## 알림 대상

`suspects`는 `suspects.json` 그대로다. 실패한 확인에만 있고, 알림을 보낸 기록은 아니다.

| 필드 | 타입 | 뜻 |
|---|---|---|
| `schema_version` | 정수 | 1 |
| `service`, `target_version` | 문자열 | 대상 |
| `repository` | 문자열 | 코드 저장소 `<소유자>/<저장소>` |
| `from`, `to` | 문자열 | PR을 찾은 범위 |
| `reason` | 문자열, 없으면 생략 | 계산하지 못한 이유. 있으면 두 목록이 빔 |
| `direct_commits` | 정수 | PR 없이 들어온 커밋 수 |
| `pull_requests` | 배열 | 관련 PR |
| `pull_requests[].number`, `.title`, `.url`, `.author` | 정수, 문자열 | PR |
| `pull_requests[].merged_at` | RFC 3339 | 병합 시각 |
| `pull_requests[].overlap` | 문자열 배열 | PR의 파일이 겹치는 실패한 기대값 파일 |
| `recipients` | 배열 | 알림 대상 |
| `recipients[].login` | 문자열 | GitHub 로그인 |
| `recipients[].role` | 문자열 | `author`, `merger`(봇이 연 PR을 병합한 사람) |
| `recipients[].pull_requests` | 정수 배열 | 그 사람의 PR |

- `pull_requests`의 정렬: 겹치는 파일이 많은 것, 병합이 늦은 것, 번호가 큰 것 순
- `recipients`는 정렬한 PR 순서의 작성자이고 중복이 없음. 작성자와 병합한 사람이 모두 봇이면 뺌

## 노트 링크

`notes`는 노트 본문 대신 파일을 가리킨다. 본문은 같은 디렉터리의 `notes.md`다.

| 필드 | 타입 | 뜻 |
|---|---|---|
| `file` | 문자열 | `notes.md` |
| `sha256` | 문자열 | 파일 내용의 16진 64자 |
| `size` | 정수 | 바이트 |
| `check_url` | 문자열 | 노트에 적은 확인 결과 링크 |

## 예시

[examples/report.json](examples/report.json)은 데모 서비스에 돌연변이 `field-items`(`/items`의 `total` 삭제)를 넣고 `run`, `compare`를 실행한 결과에, 가짜 GitHub API로 만든 `suspects`와 `notes`를 `report`로 합친 것이다. 시각과 대상 포트는 고정값으로 바꿨다. 입력 파일은 [report/testdata/example](../report/testdata/example/)에 있다.

## 호환 규칙

- 필드 추가는 `schema_version`을 유지함
- 필드 삭제와 뜻 변경은 `schema_version`을 올림
- `report` 명령은 모르는 필드를 거부하므로 결과 파일을 만든 것과 같은 버전이나 더 새 버전으로 모음

## 주의

- `expect.files[].failures[].message`, `expect.detail`, `compare`의 세 값에 대상 응답이 들어감. 공개 화면에 그대로 싣지 않음
- `expect.target`은 내부 주소일 수 있음
- `suspects`의 PR 제목과 로그인 이름은 바깥에서 온 문자열임. 화면에 넣는 쪽이 이스케이프함
