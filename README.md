# deploy-check

배포 직후 기존 서버 기능이 새 버전에서도 동작하는지 확인하는 저장소다.

- 사람이 정한 기대값을 Hurl로 실행한다
- 이전 버전과 응답을 비교한다
- 규칙으로 배포 노트를 만든다

`bot-record` 2단계(배포 확인과 배포 노트)를 구현한다. 설계 원본은 `bot-loop/bot-record`의 `areas/02-deploy-check/README.md`.

## 하는 일

- 기대값 디렉터리(`expect/`)의 Hurl 파일을 대상 주소에 실행하고 JSON 보고를 규칙으로 판정한다(통과 / 실패 / 판정 불가)
- 기대값 경로는 사람만 바꾼다. CI가 기대값 변경 PR의 사람 승인 라벨을 검사한다
- 같은 요청을 기존 버전 둘과 새 버전에 보낸다. 기존 버전끼리 다른 필드는 노이즈로 제외하고 새 버전에서만 달라진 응답과 새 버전에서만 빠진 로그 종류를 보고한다
- 테스트마다 논리 DB를 분리해 공유 DB가 만드는 거짓 실패(false failure)를 막는다
- 설정 저장소 push의 `task.v1`을 처리해 일회용 Kubernetes Job으로 확인을 실행한다(로컬은 kind). 웹훅 수신과 서명 검증은 `bot-runtime` 관문이 맡는다
- 두 버전 사이 머지된 PR로 규칙 기반 배포 노트를 만들고, 요약 문장은 PR 번호 근거가 있을 때만 싣는다
- 확인, 비교, 알림 대상, 노트의 결과 파일을 `report.json` 하나로 모은다([보고 형식](docs/report-format.md))
- 통과하면 promote를 제안한다. 승인은 `bot-approval`, 실행은 `bot-guard`가 맡는다

## 하지 않는 일

- 기대값 작성·수정. 에이전트는 기대값 초안을 PR로 낼 수 있지만 머지 조건은 사람 승인이다
- 배포, promote, 롤백 실행. 봇은 `{action, target, reason}` 제안만 낸다
- 운영 트래픽 녹화·재생. 개인정보 마스킹이 선행 조건이라 범위 밖

## 폴더

| 경로 | 내용 | 상태 |
|---|---|---|
| `.github/workflows/ci.yml` | 이 저장소 CI | 있음 |
| `cmd/deploycheck/` | 실행·비교·노트 CLI | `run`, `job`, `handle`, `isolated`, `compare`, `suspects`, `notes`, `summarize`, `report`, `db-sweep`, `lint`, `expect-guard`, `mutate`만 있음 |
| `runrecord/` | 실행 한 번의 `record.Span` 생성과 JSON Lines 저장 | 있음 |
| `run/` | Hurl 실행, 보고 판정, 대상 버전 확인 | 있음 |
| `runid/` | 실행 id | 있음 |
| `job/` | 확인 Job 생성, 대기, 결과 수집, 삭제 | 있음 |
| `targets/` | 서비스 허용 목록, push 이벤트 해석, 버전 추출 | 있음 |
| `deployverify/` | `task.v1` 처리기, contents API 파일 읽기 | 있음 |
| `ghapi/` | 읽기 전용 GitHub 클라이언트 | 있음 |
| `merged/` | 두 버전 사이의 병합된 PR 목록 | 있음 |
| `suspects/` | 관련 PR 정렬, 알림 대상, 이전 통과 버전 | 있음 |
| `rundb/` | 실행별 Postgres 논리 DB 생성, 삭제, 정리 | 있음 |
| `isolate/` | DB 하나에 묶인 대상 프로그램의 확인 실행 | 있음 |
| `internal/neutral/` | 출력의 CI 로그 명령 무력화(`neutraltest`는 테스트용 확인) | 있음 |
| `internal/pgtest/` | 통합 테스트용 Postgres 컨테이너 | 있음 |
| `suite/` | 기대값 디렉터리 읽기와 lint | 있음 |
| `mutate/` | 돌연변이 거짓 통과율 측정 | 있음 |
| `guard/` | 기대값 변경의 승인 확인과 약해진 단언 표시 | 있음 |
| `.github/CODEOWNERS` | `expect/`, `.github/`, `guard/`, `suite/`의 리뷰 담당 | 있음 |
| `compare/` | 기존 둘·새 버전 3자 응답 비교와 로그 종류 비교 | 있음 |
| `notes/` | 배포 노트 분류 규칙과 Markdown | 있음 |
| `summary/` | 모델 요청과 요약 문장의 PR 번호 근거 검사(표준 라이브러리만 씀) | 있음 |
| `report/` | 결과 파일을 `report.json`의 내용으로 모음 | 있음 |
| `expect/` | 서비스별 기대값 Hurl 파일(사람만 수정) | 계획 |
| `demo/` | 로컬 확인용 데모 서비스, 돌연변이 스위치, Postgres 주문 저장소(`demo/pgstore`) | 있음 |
| `cmd/demo/` | 데모 서비스 실행 파일 | 있음 |
| `deploy/` | Job·권한 매니페스트, 이미지, [kind 사용법](deploy/kind/README.md) | 있음 |
| `docs/` | 설계 메모, 측정 결과 | [v0.1 계약](docs/design/v0.1.md), [v0.2 계약](docs/design/v0.2.md), [DB 격리 측정](docs/measurements/db-isolation.md), [보고 형식](docs/report-format.md)과 [예시](docs/examples/report.json) |

## 기대값 형식

```text
expect/<service>/meta.yaml
expect/<service>/<이름>.hurl
```

```yaml
service: demo              # 디렉터리 이름과 같아야 함
owner: platform-team       # 담당 팀. 소문자·숫자·하이픈 3~40자
expected_source: human     # v0.1은 human만 허용
```

```sh
go run ./cmd/deploycheck lint [--root expect]
```

- 서비스 이름과 `.hurl` 파일 이름은 `^[a-z0-9][a-z0-9-]{0,62}$`. 디렉터리에는 `meta.yaml`과 `.hurl` 일반 파일만 둠
- 위반은 표준 출력에 `<파일>:<줄>: <규칙>: <설명>`, 서비스 수와 위반 수는 표준 오류에 씀
- 모든 요청에 응답 줄과 상태 코드를 적음(`*` 불가). 서비스마다 4xx를 기대하는 요청이 하나 이상 있어야 함
- URL은 `{{base_url}}/`로 시작함. `base_url`은 캡처할 수 없음(캡처가 실행 인자의 값을 덮어씀)
- `[Options]`는 `compressed`, `delay`, `location`, `max-redirs`만 허용함
- Hurl 문법의 일부만 받음. 본문은 JSON만 되고 XML, 여러 줄 문자열, `file,`, `base64,`, `hex,`는 `syntax` 위반
- 헤더 이름은 영문자·숫자·하이픈, `[Query]`·`[Form]`·`[Cookies]`·`[Captures]`·`[Options]`의 이름은 밑줄까지 허용함
- 규칙 이름: `meta_missing`, `meta_invalid`, `name`, `unexpected_file`, `syntax`, `no_request`, `no_assert`, `status_wildcard`, `no_failure_path`, `target`, `option`

## 기대값 변경 승인

```sh
GITHUB_TOKEN=<읽기 토큰> deploycheck expect-guard --repo <소유자/저장소> --pr <번호> --head <커밋 40자> [--base HEAD] [--root expect] [--summary <파일>]
```

PR 커밋을 받아 둔 git 저장소의 루트에서 실행함. CI 워크플로(`expect-guard.yml`)는 아직 없어 지금은 자동으로 검사하지 않음(#4)

승인 절차

1. 기대값을 바꾼 PR의 마지막 push 뒤에 사람이 `기대값-승인` 라벨을 담
2. 라벨을 단 뒤 CI 요약의 「약해진 단언」과 바뀐 파일의 커밋이 본 것과 같은지 다시 확인함. 라벨은 특정 커밋에 묶이지 않음
3. 새 커밋을 push했거나 검사가 거부하면 라벨을 떼고 다시 담

승인 조건(모두 만족해야 함)

- PR의 현재 head가 `--head`와 같음
- 라벨이 있고 그 라벨의 마지막 이벤트가 `labeled`
- 라벨을 단 계정이 `User`이고 GitHub App을 거치지 않음
- 라벨을 단 사람이 PR 작성자도 마지막 push를 한 사람도 아님. 에이전트가 저장소 주인 계정으로 PR을 열면 주인은 승인할 수 없음
- 라벨 시각이 마지막 push보다 1초 이상 뒤(저장소 활동 API의 서버 시각)

| 종료 코드 | 뜻 |
|---|---|
| 0 | 통과(`expect/` 변경 없음, 또는 승인됨) |
| 1 | 승인 조건 불만족 |
| 2 | 인자 오류, `GITHUB_TOKEN` 없음 |
| 3 | 판정 불가(API 오류, head가 바뀜, git 실패) |
| 4 | 요약 파일을 쓰지 못함 |

- API 주소는 `GITHUB_API_URL`, 없으면 `https://api.github.com`
- 약해진 단언 종류: `file_removed`, `request_removed`, `status_changed`, `status_widened`, `assert_removed`, `duration_relaxed`, `option_added`, `unreadable`. 표시만 하고 통과 여부는 라벨로 정함
- 요청 본문·요청 헤더·`[Query]`·`[Captures]` 변경과 응답 줄의 HTTP 버전 삭제는 표시하지 않음
- `--summary`는 900KiB까지 씀(Actions 요약 상한 1MiB). 바뀐 파일 표는 450KiB까지. 넘는 행은 수만 적고, 내용은 job 로그의 `changed:`, `weakened:` 줄에서 확인함
- 브랜치 보호(필수 검사, Code Owners 리뷰)가 없으면 검사가 실패해도 병합할 수 있음

## 실행과 판정

```sh
go build -o "${TMPDIR:-/tmp}/deploycheck" ./cmd/deploycheck
"${TMPDIR:-/tmp}/deploycheck" run --suite expect/<service> --target <url> \
  --target-version <버전> --bot-version <버전> --trigger <human|schedule|interject|bot> --data-scope internal \
  [--hurl hurl] [--out out] [--timeout 2m] \
  [--version-path <경로> --version-header <헤더> [--version-wait 1m]] [--run-id <16진 16자>] [--result-line]
```

- `--version-path`와 `--version-header`를 함께 주면 실행 전에 대상이 `--target-version`을 연속 3번 응답할 때까지 `--version-wait`만큼 기다리고, 실행 뒤에 한 번 더 확인함. 어긋나면 판정 불가(`version_mismatch`), 모두 맞으면 `version_checked: true`
- `--result-line`은 표준 출력에 `deploycheck-result: <JSON 한 줄>`만 씀. 1MiB를 넘으면 쓰지 않고 종료 코드 4

- `--target-version`, `--bot-version`, `--trigger`, `--data-scope`는 필수. `--data-scope`는 `internal`만 받음. 실패 문구에 응답 값이 들어가므로 고객 데이터 대상은 실행하지 않음
- Hurl 8.1.0만 판정함. 다른 버전은 판정 불가. 설치는 [Hurl 설치 문서](https://github.com/Orange-OpenSource/hurl/blob/8.1.0/docs/installation.md)를 따름
- `--target`은 `http(s)://호스트[:포트]`. 경로, 쿼리, 사용자 정보가 있으면 거부함
- 실행 전에 `--suite`를 lint함. 위반이 있으면 모두 출력하고 Hurl을 실행하지 않음
- `--suite`의 `.hurl` 파일을 이름순으로 하나씩 실행함. 요청 하나의 상한은 30초
- 통과한 파일에서 실행된 요청 수가 파일에 적힌 수(`declared_requests`)와 다르면 판정 불가(`entries_missing`)
- 결과에 `suite_digest`(`meta.yaml`과 `.hurl`의 이름·내용 해시)와 `expected_source`를 남김
- Hurl에는 `PATH`, `TMPDIR`, 빈 `HOME`과 `XDG_CONFIG_HOME`만 넘김. 프록시 변수를 넘기지 않아 대상에 직접 연결함
- 결과는 `<out>/result.json`(권한 0600)과 표준 출력에 남김. 시작할 때 이전 `result.json`, `suspects.json`, `notes.json`, `notes.md`, `report.json`을 지움. 인자 오류로 끝나도 지움(`-h` 제외). `compare.json`은 `run`보다 먼저 만들 수 있어 둠
- span을 남기지 못하면 `result.json`도 남기지 않고 종료 코드 4. 판정은 저장 전에 표준 출력에 나오므로 호출한 쪽은 종료 코드로 판단함
- 상태나 버전 단언이 틀리면 Hurl이 그 요청의 나머지 단언을 평가하지 않아 실패 목록에 뒤 단언이 없을 수 있음
- 판정 불가의 이유는 `reason`에 코드로, Hurl 표준 오류의 마지막 2KiB는 `detail`에 남김. 응답 값이 섞일 수 있음
- CI 러너가 명령으로 읽지 않게 화면에 쓰는 파일 이름, 파일별 판정, 이유, 오류의 `##[`를 `## [`로, 파일별 판정, 이유, 오류의 줄 머리(앞 공백 포함) `::`를 `: :`로 바꿈. 다른 하위 명령의 이유와 오류 출력도 같음. 플래그 해석 오류(없는 플래그, 잘못된 값), 임시 폴더를 지우지 못한 오류의 로그, 데모 서비스의 오류 출력도 오류에 포함함. 영문자, 숫자, `._-/` 밖의 문자가 있는 파일 이름은 따옴표로 감쌈. `--result-line`의 JSON은 바꾸지 않음

| 종료 코드 | 뜻 |
|---|---|
| 0 | 통과 |
| 1 | 실패(단언 실패, `lint` 위반) |
| 2 | 인자나 입력 오류. 실행하지 않음(`run`의 lint 위반 포함, `lint`의 서비스 0개·읽기 실패 포함) |
| 3 | 판정 불가(도구 없음·버전 다름, 시간 초과, 보고 없음·불일치, 연결 실패, 단언 없는 요청, 요청 수 불일치) |
| 4 | 결과나 기록을 저장하지 못함 |

`go run`은 0이 아닌 종료 코드를 모두 1로 바꾸므로 코드를 구분하려면 빌드한 파일로 실행함

## Kubernetes Job으로 실행

```sh
deploycheck job --service <이름> --version <버전> --image <이미지> --target <클러스터 안 주소> \
  --version-path <경로> --version-header <헤더> \
  --bot-version <버전> --trigger <human|schedule|interject|bot> --data-scope internal \
  [--version-wait 5m] [--timeout 2m] [--namespace deploy-check] [--context <이름>] [--kubeconfig <파일>] [--out out]
```

- `deploy/rbac.yaml`을 먼저 적용함. 로컬 실행 순서는 [kind 사용법](deploy/kind/README.md)
- 클러스터 밖에서는 `--context`가 필수. 안에서는 Pod의 ServiceAccount를 쓰고 `--context`, `--kubeconfig`를 거부함
- `--image`는 `latest`가 아닌 태그나 다이제스트가 있어야 함. 이미지는 `deploy/Dockerfile`로 만들고 `/expect/<service>`에 기대값을 담음
- Job 이름은 `dc-<run_id>`. Pod 로그의 결과 줄을 읽고 요청한 실행의 것인지, 컨테이너 종료 코드와 맞는지 대조함
- Job 생성이 4xx 거절이 아닌 오류(시간 초과, 연결 끊김, 5xx)로 끝나면 Job을 조회해 이 확인의 것이면 지움. 조회나 삭제에 실패하면 `cleanup_error`를 남김
- 통과 결과에 `version_checked`가 없으면 `job_result`
- 파일별 판정이 `pass`, `fail`, `undecidable` 밖이거나 전체·파일별 이유가 [이유 코드 표](docs/report-format.md) 밖이면 결과를 버리고 `job_result`. 이미지의 `deploycheck`가 더 새 버전이라 이유 코드가 늘었을 때도 같음
- 수집이 끝나거나 취소되거나 실패하면 Job과 Pod을 지움. 삭제에 실패하면 판정은 그대로 두고 `cleanup_error`를 남기며 600초 뒤 TTL이 지움
- 판정 불가 이유: `job_create`, `job_api`, `job_timeout`, `job_pod`, `job_result`, `version_mismatch`, `cancelled`
- 시작할 때 지우는 이전 출력은 `run`과 같음. 인자 오류로 끝나도 지움(`-h` 제외)
- 종료 코드는 `run`과 같음

## 설정 저장소 push 처리

```sh
GITHUB_TOKEN=<읽기 토큰> deploycheck handle --task task.json --event push.json --rules <파일> --image <이미지> \
  [--namespace deploy-check] [--context <이름>] [--kubeconfig <파일>] [--out out]
```

- 기록해 둔 `task.v1`과 push 이벤트를 재생함. 네트워크 포트를 열지 않음. API 주소는 `GITHUB_API_URL`, 없으면 `https://api.github.com`
- 버전이 바뀐 서비스마다 `job`과 같은 Job을 규칙 파일 순서로 하나씩 실행함. 실행 id는 `task_id`, 서비스, 버전에서 만들어 같은 작업의 재시도는 같은 Job을 이어서 기다림
- 결과는 `<out>/<service>/result.json`과 `spans.jsonl`. 규칙의 모든 서비스에서 `run`과 같은 이전 출력을 먼저 지움. 한 서비스에서 실패해도 나머지를 지우고 종료 코드 4. 인자 오류로 끝나도 지우고(`-h` 제외), 규칙 파일을 읽지 못하면 `<out>` 아래에서 `spans.jsonl`이 있는 디렉터리를 대상으로 함
- `task.v1`의 `deadline`은 이벤트·파일 읽기에도 적용함. 읽는 중에 지나면 Job을 만들지 않고 결과 없이 종료 코드 3
- 읽기를 마친 뒤 `deadline`이 지나 시작하지 못한 서비스는 판정 불가(`cancelled`)
- 모든 서비스의 버전을 읽은 뒤에 Job을 만듦. 하나라도 읽기나 추출에 실패하면 Job을 만들지 않음

규칙 파일 예시는 [deploy/targets.example.yaml](deploy/targets.example.yaml). 모르는 필드는 거부함

| `version` | 읽는 값 |
|---|---|
| `{kustomize_image: <이름>}` | `images[]`에서 `name`이 같은 항목 하나의 `newTag`와 `digest` |
| `{pointer: <위치>, digest_pointer: <위치>}` | RFC 6901 JSON Pointer 위치의 문자열. `digest_pointer`는 선택 |

- 값은 YAML 문자열만 받음. 따옴표 없는 `1.10`은 실수라 추출 오류
- `target_version`은 태그, 태그가 없으면 다이제스트
- 태그가 같고 다이제스트만 바뀐 커밋도 확인하지만, 버전 헤더가 태그를 싣는 대상은 이전 Pod과 새 Pod을 구분하지 못함

| 무시 이유 | 조건 |
|---|---|
| `repository_not_allowed` | 저장소가 규칙에 없음(대소문자 구분 없음) |
| `other_branch` | `ref`가 규칙의 브랜치가 아님 |
| `branch_event` | 브랜치 생성·삭제 |
| `no_matching_file` | 바뀐 파일에 규칙의 `file`이 없음. 강제 push와 커밋 2048개는 모든 파일을 비교 |
| `removed` | `after`에 파일이 없음. 커밋을 읽을 수 있을 때만 |
| `version_unchanged` | `before`와 `after`의 태그와 다이제스트가 같음 |

| 종료 코드 | 뜻 |
|---|---|
| 0 | 모두 통과하거나 모두 무시 |
| 1 | 실패한 서비스가 있음 |
| 2 | 인자, 규칙 파일, `task.v1`, push 이벤트 오류 |
| 3 | 실패 없이 판정 불가가 있음, 이벤트나 파일을 읽지 못함, 버전 추출 오류 |
| 4 | 결과나 기록을 저장하지 못함. 실패·판정 불가보다 앞섬 |

## 실행별 Postgres DB로 실행

```sh
DEPLOYCHECK_DB_ADMIN_URL=postgres://dc_admin@<호스트>:<포트>/postgres \
DEPLOYCHECK_DB_RUN_URL=postgres://dc_run@<호스트>:<포트>/postgres \
deploycheck isolated --suite <기대값 디렉터리> --db-template demo_template --target-version <버전> \
  --bot-version <버전> --trigger <human|schedule|interject|bot> --data-scope internal \
  [--hurl hurl] [--out out] [--timeout 2m] -- <프로그램> [인자...]
deploycheck db-sweep [--older-than 1h] [--dry-run]
```

- 템플릿을 복제해 `dcrun_<UTC 시각>_<run_id>` DB를 만들고, 그 DB의 접속 URL을 `DATABASE_URL`로 준 프로그램을 띄워 확인한 뒤 DB를 지움
- 프로그램은 stdout 첫 줄에 `listening <loopback ip>:<포트>`를 30초 안에 써야 함. 환경 변수는 `PATH`, `TMPDIR`, 빈 `HOME`, `DATABASE_URL`만 받음. stderr는 접속 정보가 섞일 수 있어 버림
- 접속 정보는 환경 변수로만 받음. 두 URL의 계정이 같으면 거부함. 실행 URL은 `postgres://` 형식이고 DB 이름만 바꿔 씀
- `--timeout`은 30분 이하. 판정 불가 이유: `db_create`, `target_start`, `target_exit`과 `run`의 이유
- DB 삭제에 실패하면 판정은 그대로 두고 `cleanup_error`에 DB 이름을 남김. `db-sweep`으로 지움
- `db-sweep`은 1시간 이상 지난 실행 DB만 지우고 세션이 있는 DB는 `in_use`로 남김(`FORCE` 미사용). 종료 코드는 성공 0(`in_use` 포함), 인자 오류 2, 접속·삭제 실패 4
- 시작할 때 지우는 이전 출력은 `run`과 같음. 인자 오류로 끝나도 지움(`-h` 제외). `--` 뒤의 `--out`은 프로그램의 인자라 지울 위치로 읽지 않음. `--`를 빠뜨리면 첫 남는 인자 앞의 `--out`만 읽음(플래그 해석 오류가 함께 있으면 마지막 `--out`)
- 남은 실행 DB가 50개 이상이면 새로 만들지 않음

템플릿 준비(superuser로 한 번). 비밀번호와 `pg_hba.conf`는 환경에 맞게 설정함

```sql
CREATE ROLE dc_run LOGIN;
CREATE ROLE dc_admin LOGIN CREATEDB IN ROLE dc_run;
CREATE DATABASE demo_template;
-- demo_template에 접속해 demo/pgstore/schema.sql을 적용한 뒤
GRANT SELECT, INSERT ON orders TO dc_run;
ALTER DATABASE demo_template WITH IS_TEMPLATE true ALLOW_CONNECTIONS false;
```

데모 서비스는 `DATABASE_URL`이 있으면 주문을 저장하고 `GET /orders`를 제공함. 접속하지 못하면 종료 코드 1

## 3자 응답 비교

```sh
go build -o "${TMPDIR:-/tmp}/deploycheck" ./cmd/deploycheck
"${TMPDIR:-/tmp}/deploycheck" compare --primary <url> --secondary <url> --candidate <url> --requests <파일> \
  --target-version <버전> --bot-version <버전> --trigger <human|schedule|interject|bot> --data-scope internal \
  [--repeat 3] [--timeout 5m] [--allow-writes] [--out out]
```

- `primary`와 `secondary`는 기존 버전 둘, `candidate`는 새 버전. 세 주소의 호스트와 포트는 서로 달라야 함. `localhost`, `127.0.0.1`, `::1`은 같은 호스트로 보고 포트 앞의 0은 무시함
- 요청마다 primary → candidate → secondary 순서로 `--repeat`번(1~10) 보냄
- 응답을 `status`, `content-type`, `body:<JSON Pointer>`로 나누고 타입과 값을 따로 비교함. JSON이 아닌 본문은 `body` 하나이고 값은 SHA-256
- 기존 둘이 한 번이라도 다른 부분은 잡음. 기존 둘이 같고 새 버전만 다르면 차이(실패). 새 버전이 더한 필드도 차이
- 의도한 변경도 실패로 나옴. 옳고 그름은 사람이 보고를 보고 정함

요청 파일. 예: [`compare/testdata/requests/demo.yaml`](compare/testdata/requests/demo.yaml)

```yaml
schema_version: 1
service: demo
requests:
  - {name: items, method: GET, path: /items}
  - name: order
    method: POST
    path: /orders
    headers: {X-Request-Source: deploy-check}
    json: {item_id: 1, quantity: 2}
```

- 요청 이름은 `^[a-z0-9][a-z0-9-]{0,62}$`이고 중복 불가. `path`는 `/` 하나로 시작함
- 메서드는 `GET`, `HEAD`, `POST`, `PUT`, `PATCH`, `DELETE`. `GET`, `HEAD` 외의 요청은 `--allow-writes`가 있어야 보냄. 쓰기 비교는 버전마다 DB를 나눈 테스트 환경에서만 씀
- `Host` 헤더와, 이름에 `auth`, `cookie`, `credential`, `jwt`, `key`, `passwd`, `password`, `secret`, `session`, `signature`, `token` 가운데 하나가 든 헤더는 거부함(대소문자 구분 없음). `Idempotency-Key`도 걸림
- 비밀값 검사는 헤더 이름만 봄. 허용한 헤더의 값, `path`, `json`에 든 비밀값은 찾지 않음
- 요청 하나의 상한은 30초, 응답 본문 1MiB, 응답 하나의 사실 20,000개. 리다이렉트를 따라가지 않고 프록시를 쓰지 않음

| 순서 | 조건 | 요청의 판정 |
|---|---|---|
| 1 | 세 대상 가운데 하나라도 연결 실패, 시간 초과, 본문 읽기 실패 | `undecidable`(`request_error`, 전체 상한은 `timeout`, 취소는 `cancelled`) |
| 2 | 응답이나 사실의 상한 초과 | `undecidable`(`response_limit`) |
| 3 | `status`가 잡음 | `undecidable`(`baseline_unstable`) |
| 4 | 차이가 있음 | `fail` |
| 5 | 본문이 있는데 잡음 없는 본문 사실이 0개 | `undecidable`(`no_comparable`) |
| 6 | 그 밖 | `pass` |

- `<out>/compare.json`(권한 0600)에 요청별 잡음 필드와 차이(필드, 타입·값, 세 값, 나온 횟수)를 씀. 필드 이름과 값은 200자까지
- 상한을 먼저 넘긴 대상이 있어도 그 차례의 나머지 대상에 보냄. 연결 실패가 있으면 `request_error`
- `request_error`에는 `cause`를 붙임: `connection_refused`, `dns`, `tls`, `timeout`(요청 하나의 30초 상한), `body_read`, `other`. 오류 문구와 어느 대상인지는 싣지 않음
- JSON이 아닌 본문(HTML의 시각, 요청 id 등)이 요청마다 바뀌면 `no_comparable`이 됨
- 종료 코드는 `run`과 같음(0 통과, 1 실패, 2 인자·요청 파일 오류, 3 판정 불가, 4 저장 실패)

### 빠진 로그 종류

```sh
deploycheck compare ... --primary-log <파일> --secondary-log <파일> --candidate-log <파일> [--log-field event] [--log-settle 2s]
```

- 로그는 JSON Lines. 줄마다 `--log-field`의 문자열이 종류. 종류는 `^[A-Za-z0-9_.:-]{1,100}$`만 받고 그 밖의 줄은 `unparsed`로 셈
- 요청을 보내는 동안 늘어난 줄만 읽음. 마지막 요청 뒤 `--log-settle`(0~60초)을 기다림. 줄바꿈으로 끝나지 않은 마지막 줄은 읽지 않음
- 종류의 유무만 비교함. 건수와 내용은 보지 않음

| primary | secondary | candidate | 결과 |
|---|---|---|---|
| 있음 | 있음 | 없음 | `missing`. 실패 |
| 없음 | 없음 | 있음 | `added`. 보고만 함 |
| 한쪽만 있음 | | 무관 | `noise` |

- 세 파일은 함께 줌. 일부만 주거나 같은 파일을 두 번 주면 종료 코드 2
- 판정 불가: `log_unreadable`(열거나 읽지 못함. 시작할 때면 요청을 보내지 않음), `log_rotated`(파일이 줄었거나 다른 파일로 바뀜, 시작 위치 앞 4KiB가 달라짐), `log_empty`(한 파일이라도 종류가 0개), `log_limit`(늘어난 양이 64MiB 초과, 종류가 1,000개 초과), `timeout`, `cancelled`
- 전체 판정은 응답과 로그를 합침. 하나라도 실패면 실패
- 한계: 파일을 비우고 다시 쓰는 교체(copytruncate)는 시작 위치 앞 4KiB로 알아냄. 시작할 때 빈 파일이었거나 다시 쓴 내용의 그 구간이 바이트까지 같으면 알아내지 못하고, 교체 전에 쓰인 줄은 빠짐
- 파일만 읽음. 클러스터에서는 로그 수집기가 버전별로 나눠 둔 파일을 씀

## 보고 모음

```sh
deploycheck report [--out out] [--require-compare]
```

- `<out>`의 `result.json`(필수), `compare.json`, `suspects.json`, `notes.json`을 읽어 `report.json`(권한 0600)을 씀. 확인을 새로 실행하지 않고 span도 남기지 않음
- 시작할 때 이전 `report.json`을 지움. 인자 오류로 끝나도 지움(`-h` 제외)
- `result.json`이 `fail`이 아닌데 `suspects.json`이 있으면 입력 오류(종료 코드 2)
- 기대값이나 비교에 실패가 있으면 `fail`, 없고 판정 불가가 있으면 `undecidable`. `--require-compare`는 비교 결과가 없는 통과를 `undecidable`(`compare_missing`)로 바꿈
- 종료 코드는 전체 판정을 따름(0, 1, 3). 인자·파일 읽기·대조 오류는 2, 저장 실패는 4
- 필드와 이유 코드는 [보고 형식](docs/report-format.md)

## 실행 기록

`run`, `job`, `isolated`는 실행한 뒤 `<out>/spans.jsonl`에(`handle`은 `<out>/<service>/spans.jsonl`에) `record.Span`(`bot-record` v0.1.1) 한 줄을 덧붙임(권한 0600). 이 명령들은 OTLP로 보내지 않음

| 속성 | 값 |
|---|---|
| `bot.id` | `deploy-verify` |
| `bot.version`, `bot.trigger`, `bot.data_scope` | 같은 이름의 인자 값 |
| `bot.task_key` | `<service>@<target_version>`. 같은 배포를 다시 확인하면 같은 값 |
| `bot.execution_status` | 통과·실패는 `success`, 판정 불가(시간 초과 포함)는 `undecidable` |
| `bot.expected_source` | `meta.yaml`의 `expected_source` |
| `bot.rule_version` | `suite_digest` |
| `bot.latency_ms` | 실행 시간 |
| `bot.deploy_check.service` | 대상 서비스 |
| `bot.deploy_check.target_version` | `--target-version`. 호출한 쪽이 준 값이며 응답에서 읽지 않음 |
| `bot.deploy_check.verdict` | `pass`, `fail`, `undecidable` |
| `bot.deploy_check.reason` | 판정 불가일 때만 |
| `bot.deploy_check.kind` | `expect` |
| `bot.deploy_check.run_id` | 실행 id. `job`, `isolated`, `run --run-id`만 |
| `bot.deploy_check.version_checked` | 대상의 응답에서 버전을 확인했는지 |
| `bot.deploy_check.cleanup` | Job이나 DB를 지우지 못했을 때만 `failed` |

- 응답 값, 실패 문구, 대상 주소는 span에 넣지 않음
- Job이 결과를 내기 전에 끝난 판정 불가(`job_*`, 그때의 `cancelled`)는 기대값을 알 수 없어 `bot.expected_source`와 `bot.rule_version`이 없음
- 인자 오류처럼 실행 전에 거부한 호출은 span을 남기지 않음
- 런타임 워커에서 실행하면 필수 속성 여섯 개와 `bot.latency_ms`는 `bot-runtime`이 채우고 OTLP로 보냄. 처리기는 `runrecord.Attributes`가 돌려주는 전용 속성만 넘기고, 검사 오류가 나면 실행을 실패로 끝냄. 처리기의 연결은 bot-loop/bot-runtime#38
- 런타임은 처리기가 `bot.execution_status`를 남기지 않으면 `success`로 채움. 판정 불가면 연결하는 쪽이 `undecidable`을 남겨야 함
- `compare`의 span은 `bot.expected_source: previous_run`, `bot.rule_version`은 요청 파일의 SHA-256, `bot.deploy_check.kind: compare`이고 `difference_count`, `noise_count`를 더함. 로그를 비교하면 `log_missing_count`도 더함(종류 이름은 넣지 않음). `run_id`, `version_checked`, `cleanup`은 없음. 판정 불가의 `reason`은 첫 판정 불가 요청의 이유

## 거짓 통과율 측정

```sh
go build -o "${TMPDIR:-/tmp}/deploycheck" ./cmd/deploycheck
"${TMPDIR:-/tmp}/deploycheck" mutate --suite expect/demo --out docs/measurements/demo-mutation.md \
  --note <기대값 상태> [--hurl hurl]
```

- 데모 서비스를 `127.0.0.1` 임의 포트에 띄워 돌연변이 없이 1회, 돌연변이 21개를 하나씩, 다시 돌연변이 없이 1회 실행함. 실행 하나의 상한은 2분
- 앞뒤의 돌연변이 없는 실행이 통과가 아니면 측정이 무효라 문서를 쓰지 않음
- 거짓 통과율은 `놓친 수 / (잡은 수 + 놓친 수)`. 판정 불가는 분모에서 빼고, 하나라도 있으면 문서 첫머리에 「측정 미완료」를 적음
- 놓친 돌연변이는 「기대값 보강」 이슈로 남기고 문서에 번호를 적음. 측정한 쪽은 `expect/`를 고치지 않음
- 측정 문서는 승인된 `expect/demo`(#7)가 main에 들어간 뒤에 만듦. 아직 없음

| 종료 코드 | 뜻 |
|---|---|
| 0 | 21개를 모두 잡음 |
| 1 | 놓친 돌연변이가 있음 |
| 2 | 인자 오류, `--note` 없음, 기대값 세트 오류. 문서를 쓰지 않음 |
| 3 | 판정 불가가 있음(문서를 씀), 돌연변이 없는 실행이 통과하지 않음(문서를 쓰지 않음) |
| 4 | 문서를 쓰지 못했거나 실행 환경 오류(임시 폴더, 포트) |

## 권한 경계

원칙: 모델(LLM)을 호출하는 프로세스는 변경 권한 토큰을 갖지 않는다. 배포·promote 같은 변경은 bot-approval 승인 → bot-guard 실행으로만 처리한다.

| 프로세스 | 모델 | 갖는 토큰 | 들어오는 신뢰할 수 없는 입력 |
|---|---|---|---|
| 웹훅 수신기 `deploycheck serve` | 없음 | 웹훅 서명 비밀값 | 웹훅 본문(서명 검증 뒤에도 값은 허용 목록으로 재검사) |
| 실행기 `deploycheck run/job` | 없음 | 테스트 네임스페이스 한정 ServiceAccount(Job 생성·조회·삭제), GitHub 읽기 전용 토큰 | 대상 서비스 응답 |
| 배포 노트 요약 | 있음 | 모델 API 키만 | PR 제목·본문(규칙 코드가 수집해 전달) |
| promote | 없음 | 없음. `record.ProposedAction` → bot-approval 승인·서명 → bot-guard 실행기 | - |

- 실행기 ServiceAccount는 서비스 네임스페이스나 설정 저장소에 쓰지 못한다
- 요약 모델은 GitHub·클러스터에 직접 접근하지 않는다

## 다른 저장소와 연결

- `bot-record`: 실행마다 `record.Span`(`bot.expected_source` 포함)을 남긴다
- `bot-runtime`: 봇 정의 `bots/deploy-verify/bot.yaml`을 등록한다. `reconcile` 기대 목록은 런타임이 정의에서 만든다(bot-loop/bot-runtime#30)
- `bot-approval`: promote 제안을 `record.ProposedAction`으로 넘긴다. 승인자 재확인, 커밋 SHA 고정, 만료는 게이트가, 1회 실행은 bot-guard가 맡는다
- `bot-guard`: 승인된 promote를 실행하는 쪽. deploy-check는 promote 토큰을 갖지 않는다

## 검증

```sh
gofmt -l .
go vet ./...
go vet -tags 'hurl integration' ./...
go vet -tags kind ./...
golangci-lint run --build-tags hurl,integration,kind ./...
go test -race ./...
go test -race -tags integration ./rundb/... ./demo/...                  # Docker 필요. CI `check` job도 실행
go test -race -v -tags 'hurl integration' -run TestHurlIsolation ./isolate/...   # Hurl 8.1.0과 Docker. CI `hurl` job도 실행
go test -race -tags hurl ./run/... ./mutate/... ./report/...   # Hurl 8.1.0 필요. CI `hurl` job도 실행
go test -race -v -tags kind ./job/...             # kind 클러스터 필요. CI `kind` job도 실행
```

## 관련 PR과 알림 대상

```sh
GITHUB_TOKEN=<읽기 토큰> deploycheck suspects --result out/result.json --repo <소유자/저장소> \
  --bot-version <버전> --trigger <human|schedule|interject|bot> --data-scope internal \
  [--from <ref>] [--to <ref>] [--spans <out>/spans.jsonl] [--rules <파일>] [--out out]
```

- 판정이 `fail`인 `result.json`만 받음. 알림은 보내지 않고 대상까지만 계산함
- `--from`이 없으면 `--spans`(기본 `<out>/spans.jsonl`)에서 같은 서비스의 기대값 확인이 마지막으로 통과한 `target_version`. `--to`가 없으면 결과의 `target_version`
- 버전이 커밋이나 태그 이름이어야 함. 다이제스트처럼 다른 값이면 `--from`과 `--to`를 줌. `handle`에는 이 인자가 없어 `ref_invalid`로 남음
- PR은 compare API의 커밋마다 연결된 병합 PR을 읽음. 커밋 제목의 `(#번호)`는 쓰지 않음
- 정렬: 실패한 기대값 파일과 겹치는 수가 많은 것, 병합이 늦은 것, 번호가 큰 것 순
- 겹침: PR의 파일이 `expect/<service>/<실패한 파일>`이거나 `suspect_paths[<실패한 파일>]`의 접두어로 시작함. 이름을 바꾼 파일은 이전 이름도 봄. PR 파일이 3,000개면 겹침 없음으로 처리하고 표준 오류에 남김
- 대상은 정렬 순서의 작성자(중복 없음). 작성자가 봇이면 병합한 사람(`role: merger`), 그 사람도 봇이면 뺌
- 결과는 `<out>/suspects.json`과 `spans.jsonl`. span에는 PR 번호와 개수만 넣음. `bot.rule_version`은 `--rules` 파일의 다이제스트, 없으면 빈 내용의 다이제스트
- `handle`은 `source_repository`가 있는 서비스가 실패하면 같은 계산을 해 `<out>/<service>/suspects.json`을 남김. 계산에 실패해도 확인의 판정과 종료 코드는 그대로

| 이유 | 조건 |
|---|---|
| `no_previous_pass` | 이전 통과가 없거나 `spans.jsonl`을 읽지 못함 |
| `ref_invalid` | `from`이나 `to`가 커밋·태그 이름이 아님(`handle`의 다이제스트 버전). `suspects` 명령의 `--from`, `--to`, `--to`가 없을 때 결과의 `target_version`이면 종료 코드 2, `spans.jsonl`에서 찾은 이전 통과 버전이면 `suspects.json`에 남기고 종료 코드 3 |
| `range_not_ahead` | `to`가 `from`보다 뒤이거나 갈라짐. 같으면 빈 목록 |
| `range_limit` | 커밋 500개 초과 |
| `github_api` | API 오류, 응답 잘림, 요청 제한. 일부만 읽은 목록은 내지 않음 |

한계: compare API의 첫 페이지는 바뀐 파일의 patch를 함께 실어, 큰 범위는 응답 상한 8MiB를 넘어 `github_api`가 될 수 있음(`notes`도 같음). 어느 크기에서 넘는지는 재지 않음

종료 코드는 대상이 정해지면 0, 위 이유가 있으면 3, 인자·입력 오류 2, 저장 실패 4

## 배포 노트

```sh
GITHUB_TOKEN=<읽기 토큰> deploycheck notes --repo <소유자/저장소> --from <ref> --to <ref> \
  --result out/result.json --check-url <https 주소> \
  --bot-version <버전> --trigger <human|schedule|interject|bot> --data-scope internal [--rules <파일>] [--out out]
```

- 두 버전 사이의 병합 PR을 규칙으로 절에 나눔. 모델을 쓰지 않음. 결과는 `<out>/notes.json`, `notes.md`, `spans.jsonl`
- `--result`의 서비스, 버전, 판정을 적고 `--check-url`을 결과 링크로 씀. 사용자 정보나 공백이 있는 주소, `https`가 아닌 주소, 2,048바이트를 넘는 주소는 거부함. `GITHUB_SERVER_URL`도 같음
- PR 링크의 기준 주소는 `GITHUB_SERVER_URL`, 없으면 `https://github.com`
- 규칙 파일이 없으면 실행 파일에 넣은 [notes/rules.yaml](notes/rules.yaml)을 씀. 모르는 필드, `sections`에 없는 절, 겹치는 절 id·라벨·type은 거부함

한 PR은 한 절에만 들어가고 위에서부터 먼저 맞는 규칙을 씀

1. 제목 접두의 `:` 앞에 `!`가 있거나 본문에 `BREAKING CHANGE: `, `BREAKING-CHANGE: `로 시작하는 줄이 있으면 `breaking`
2. `labels`에서 PR 라벨과 처음 맞는 항목(대소문자 구분 없음)
3. 제목 접두 `<type>[(scope)][!]: `의 `type`이 `types`에 있음(대소문자 구분 없음)
4. 그 밖은 `fallback`

- 빈 절은 쓰지 않음. 절 안의 순서는 병합 시각, 번호 오름차순
- 절 제목도 PR 제목과 같은 방식으로 이스케이프함
- PR 제목은 제어 문자를 공백으로 바꾸고 200자에서 자른 뒤 ASCII 문장 부호에 백슬래시, `@` 뒤에 폭 없는 공백을 넣음. 본문은 `notes.md`에 넣지 않고 `notes.json`에 4,000자까지 실음
- `notes.md`는 65,536바이트까지. 넘으면 뒤 절의 항목부터 줄이고 「표시하지 않은 PR N건」을 적음
- 확인이 실패나 판정 불가여도 노트를 쓰고 종료 코드 0. `range_not_ahead`, `range_limit`, `github_api`는 노트 없이 span만 남기고 3, 인자·입력 오류 2, 저장 실패 4

## 요약 문장

```sh
deploycheck summarize --notes out/notes.json --request-out out/summary-request.json
deploycheck summarize --notes out/notes.json --response <응답 JSON> \
  --bot-version <버전> --trigger <human|schedule|interject|bot> --data-scope internal [--out out]
```

- `summarize`는 모델을 부르지 않음. 첫 번째 형식이 모델에 줄 요청을 쓰고, 두 번째 형식이 모델이 돌려준 응답을 검사함. 실제 호출은 런타임 워커가 `summary.Model`을 구현해 맡음
- 모델을 부르는 프로세스가 받는 파일은 `summary-request.json` 하나. PR 번호, 절, 제목, 본문과 고정 문구만 있음. 본문은 PR마다 2,000자까지, 요청이 256KiB를 넘으면 뒤 PR의 본문부터 비움
- 응답 형식: `{"provider","model","input_tokens","output_tokens","sentences":[...]}`. 예시는 [summary/testdata/response/](summary/testdata/response/)에 있고 사람이 쓴 것임
- 검사를 통과한 문장을 `notes.json`의 `summary`에 넣고 `notes.md`의 「요약」 절을 다시 씀. 지운 문장은 순서와 이유만 남김
- PR 링크의 기준 주소는 `notes.json`에 저장하지 않음. `notes`를 `GITHUB_SERVER_URL`로 실행했으면 `summarize`에도 같은 값을 줌

위에서부터 먼저 맞는 이유로 문장을 지움

| 이유 | 조건 |
|---|---|
| `empty` | 공백뿐임 |
| `too_long` | 300자를 넘음 |
| `unsafe` | 제어 문자, 서식 문자(Unicode `Cf`: U+202E, 폭 없는 공백 등), 줄바꿈, `http://`, `https://`, `@`, `<`, `>`, `[`, `]`, 백틱이 있음 |
| `multiple_sentences` | `.`, `!`, `?` 뒤에 공백과 다른 글자가 이어짐 |
| `no_reference` | `#번호`가 없음 |
| `unknown_reference` | `#번호` 가운데 하나라도 노트의 PR 목록에 없음 |

- 검사는 번호가 노트의 PR인지만 확인함. 문장의 내용이 PR과 맞는지는 사람이 읽고 확인해야 함
- `#번호`가 아닌 표기(`GH-12`, `owner/repo#1`, 커밋 SHA 등)는 근거로 세지 않고 검사하지도 않음. GitHub 화면에서는 링크가 될 수 있음
- `notes.md`가 65,536바이트를 넘으면 PR 항목을 다 줄인 뒤 요약 문장을 뒤에서부터 줄이고 줄인 수를 적음
- 남은 문장이 없으면 요약 절을 빼고 `summary_empty`, 종료 코드 3. 규칙으로 만든 노트는 그대로 씀
- 응답이 JSON이 아니거나 `sentences`가 없거나 100개를 넘으면 노트를 바꾸지 않고 `summary_empty` span을 남긴 뒤 3. 인자 오류, `notes.json` 오류, 응답 파일을 못 읽는 오류는 2, 저장 실패 4

## 확인한 것과 못 한 것

- 데모 서비스: `httptest`로 응답 7종과 돌연변이 21개를 확인함. 실행 파일은 `127.0.0.1` 임의 포트에서 띄워 응답과 SIGINT·SIGTERM 종료를 확인함
- 데모 서비스의 없는 경로(404)와 메서드(405)는 `http.ServeMux` 기본 응답이라 `Content-Type`이 `text/plain`. `X-Demo-Version` 헤더는 있음
- `deploycheck run`: 판정 규칙은 보고 fixture와 셸 스크립트 가짜 Hurl로 확인함. 실제 Hurl 8.1.0은 태그 `hurl` 테스트 4개(통과, 실패, 연결 거부, `HURL_NO_ASSERT` 차단)로 데모 서비스에 실행함
- `deploycheck run`: 원격 대상, TLS 대상, 32MiB에 가까운 실제 보고는 확인하지 않음
- `deploycheck lint`: 규칙마다 위반 예시와 통과 예시(`suite/testdata/`)로 확인함. 설계 문서의 `expect/demo` 초안은 로컬에서 lint를 통과하고 Hurl 8.1.0으로 데모 서비스에 실행해 통과함. 캡처가 `--variable base_url`을 덮어쓰는 동작도 Hurl 8.1.0으로 확인함
- `deploycheck lint`: Hurl 문법 전체와 대조하지 않음. 허용 범위 밖의 올바른 Hurl 파일은 `syntax` 위반이 됨
- `deploycheck expect-guard`: 승인 조건은 가짜 API로, API 응답 해석과 페이지 넘김은 `httptest`로, 변경 읽기는 임시 git 저장소로 확인함. 실제 GitHub에서는 라벨이 없는 PR의 거부와 `expect/` 변경이 없는 PR의 통과만 로컬에서 확인함
- `deploycheck expect-guard`: 실제 라벨을 단 PR의 승인, 워크플로 `GITHUB_TOKEN`의 활동 API 읽기, 포크 PR은 확인하지 않음
- 실행 기록: 가짜 Hurl 테스트로 저장 순서와 실패를 확인함. Hurl 8.1.0(macOS arm64)으로 데모 서비스에 부록 기대값 초안을 실행해 통과(`success`)와 연결 거부(`undecidable`)의 span 두 줄을 확인함. span 생성·검사 실패(종료 코드 4)는 단위 테스트로만 확인함. 명령에서 만드는 입력이 없음
- `deploycheck mutate`: 종료 코드와 집계는 가짜 `Runner`로 확인함. 태그 `hurl` 테스트 `TestHurlMeasure`가 Hurl 8.1.0으로 21개를 실행해 잡은 수 20, 놓친 수 1(`delay-time`, 테스트용 세트가 일부러 놓침)을 확인함. 승인된 `expect/demo`의 거짓 통과율은 아직 재지 않음(#6, #7)
- `deploycheck job`: Job·Role 매니페스트는 client-go 타입으로 엄격하게 읽어 확인하고, 판정 규칙은 가짜 API 서버와 fake 클라이언트로 확인함. kind에서는 태그 `kind` 테스트 3개(통과, 버전 불일치, 다른 네임스페이스 거부)를 CI `kind` job이 실행함
- `deploycheck job`: 운영 클러스터의 admission 정책, 레지스트리 인증, NetworkPolicy, 로드 밸런서 뒤 모든 Pod의 버전, 1MiB에 가까운 결과 줄의 Pod 로그는 확인하지 않음
- `rundb`, `demo/pgstore`: 태그 `integration` 테스트가 `postgres:18.7` 컨테이너(trust 인증, `127.0.0.1`)로 확인함. `DEPLOYCHECK_PG_IMAGE`로 이미지를 바꿈. 관리형 Postgres의 역할 구성, 비밀번호 인증, TLS 접속, 큰 템플릿의 복제 시간은 확인하지 않음
- `deploycheck isolated`, `db-sweep`: 종료 순서와 실패 처리는 가짜 대상 프로그램과 가짜 Hurl로 확인함. 실제 Hurl과 Postgres는 `TestHurlIsolation`([측정](docs/measurements/db-isolation.md))으로 확인함. 실행 계정은 이름을 알면 다른 실행의 DB에도 접속할 수 있어 악의적인 대상을 가두는 경계가 아님
- `deploycheck handle`: 규칙, 추출, 처리기는 단위 테스트로, 명령은 가짜 GitHub·Kubernetes API 서버로 확인함. 실제 GitHub에는 파일 읽기(`version_unchanged`, `removed`, 읽지 못하는 저장소의 거부)만 확인함. 실제 설정 저장소 push에서 Job까지의 연결, 런타임이 보내는 `task.v1`의 모양, 커밋 2048개를 넘는 실제 이벤트는 확인하지 않음(bot-runtime#38)
- `deploycheck compare`: `httptest` 서버 셋으로 잡음·차이 구분과 상태·필드 돌연변이 14개의 실패, `delay-time`의 통과를 확인함. `request_error`의 원인 가운데 30초 상한과 상대가 보낸 TLS 경고는 오류 값으로만 확인함. 실행 파일은 데모 서비스 셋(`field-items`)에 실행해 `/total` 누락을 확인함
- `deploycheck compare`: 실제 서비스에서 반복 3회가 잡음을 모두 찾는지, 순서가 매번 다른 배열, 세 버전이 DB를 함께 쓸 때의 쓰기 영향, TLS 대상은 확인하지 않음. `localhost`, `127.0.0.1`, `::1` 외에 이름과 IP처럼 표기가 다른 같은 서버(`0.0.0.0`, `127.0.0.2`, 호스트 이름의 별칭 포함)는 주소 검사가 알아내지 못함. 버전 확인(`version_mismatch`)은 하지 않음
- 로그 종류 비교: `httptest`로 감싼 데모 서비스 셋에서 로그 5종을 하나씩 빼면 그 종류가 `missing`이고 같은 버전 셋은 차이 0건임을 확인함. 실행 파일 확인은 데모 서비스 셋(`DEMO_DROP_LOG=order_created`)에서 함
- 로그 종류 비교: 실제 로그 수집기가 나눈 파일, `--log-settle`보다 늦게 쓰는 비동기 로그는 확인하지 않음. 비교 요청 외의 트래픽이나 주기 로그가 기존 둘에만 찍히면 `missing`이 됨. 새 버전에 보낸 요청이 연결 실패나 30초 상한으로 끝나 그 로그가 없어도 `missing`이 되고 전체 판정은 실패
- `deploycheck suspects`의 대상: GitHub 로그인과 메신저 계정의 연결은 없음
- `deploycheck suspects`: 정렬, 페이지 넘김, 봇 처리, 오류는 `httptest` 가짜 API로 확인함. 실제 GitHub에서는 이 저장소의 커밋 4개 범위(PR 4개, 겹침 1개)와 갈라진 브랜치(`range_not_ahead`)를 실행함. 비공개 저장소의 토큰 권한, 다른 브랜치를 거쳐 들어온 PR, 봇 PR, 3,000개 파일 PR은 실제로 확인하지 않음
- `handle`의 관련 PR 계산: 처리기와 저장은 단위 테스트로, 실패한 Job에서 `suspects.json`까지 이어지는 명령 전체는 가짜 GitHub·Kubernetes API 서버로 확인함. 실제 GitHub와 클러스터에서는 실행하지 않음
- `deploycheck notes`: 분류, Markdown 이스케이프, 길이 제한, 저장 실패는 단위 테스트와 `httptest` 가짜 API로 확인함. 실제 GitHub에서는 이 저장소의 PR 7개 범위와 뒤집은 범위(`range_not_ahead`)를 실행함
- `deploycheck notes`: GitHub의 `gfm` 렌더러에서 이스케이프한 멘션, URL, HTML은 글자로 남음. 제목의 `#12`, `GH-12`, `owner/repo#1`, 커밋 SHA(`owner/repo@<SHA>` 포함)는 백슬래시를 붙여도 이슈나 커밋 링크가 됨. PR 제목의 서식 문자(U+202E 등)는 거르지 않음. 메신저 화면에서 보이는 모양과 폭 없는 공백이 모든 화면에서 멘션을 막는지는 확인하지 않음
- `deploycheck summarize`: 문장 검사, 요청 크기 제한, 저장 실패는 녹화 응답과 가짜 모델 단위 테스트로 확인함. 실행 파일은 이 저장소의 PR 3개 범위에서 `notes`, 요청 파일, 손으로 쓴 응답 검사를 이어 실행함. 실제 모델은 부르지 않았고 형식을 지키는 비율, 지워지는 문장의 비율, 문장 내용의 정확성은 확인하지 않음. 런타임 워커가 모델 키 외의 토큰을 갖지 않는지는 `bot-runtime`에서 확인해야 함
- `deploycheck summarize`: PR 제목만으로 256KiB를 넘는 범위는 요청을 만들지 못하고 종료 코드 2. 실제 범위에서는 겪지 않음
- 이전 출력 삭제: 인자 오류와 실패 뒤 재실행의 경우를 단위 테스트(가짜 Hurl, 가짜 Kubernetes API 서버, `isolated`는 가짜 실행기)로 확인함. `compare`, `suspects`, `notes`는 플래그 해석 오류면 이전 출력이 남음
- `deploycheck report`: 판정 합치기와 입력 거부는 단위 테스트로 확인함. 태그 `hurl` 테스트 `TestHurlExampleShape`가 Hurl 8.1.0, 데모 서비스 셋, 가짜 GitHub API로 만든 보고와 예시 JSON의 키와 타입을 대조함. 로그를 비교한 보고와 판정 불가 보고의 모양은 예시에 없음. 다음 단계 저장소가 이 형식을 읽는지는 읽는 쪽 코드가 없어 확인하지 않음
- 상한 검사(#42): 요약 900KiB, 노트 링크 2,048바이트, 주문 수량 10,000, 생성 오류 뒤 Job 삭제는 단위 테스트로만 확인함. 실제 Actions 요약 표시와 실제 API 서버의 생성 시간 초과는 확인하지 않음. 생성 요청이 조회 뒤에 늦게 처리되면 Job이 남고 `activeDeadlineSeconds`와 TTL이 정리함
- 로그 명령 무력화(#62): 임시 폴더 정리, 주문 저장소, 이벤트 로그, 데모 명령의 오류를 단위 테스트로 확인함. 실제 Actions 러너가 이 출력을 명령으로 읽지 않는지는 확인하지 않음. 신호 전송, 관리 접속 종료, 응답 쓰기의 오류는 운영체제 오류, 고정 문구, 소켓 주소만 담아 바꾸지 않음
- 승격 제안(`proposal.json`)은 형식만 [v0.2 계약](docs/design/v0.2.md)에 있고 만드는 코드가 없음(#15)
- 폴더 표의 `계획` 항목은 코드가 없어 검증을 돌리지 못함

데모 서비스 실행. 돌연변이는 `DEMO_MUTATION`에 `<kind>-<case>` 이름 하나를 넣음. `--log <파일>`을 주면 JSON Lines 로그를 덧붙이고 `DEMO_DROP_LOG`의 종류(`items_listed`, `item_viewed`, `item_not_found`, `order_created`, `order_rejected`) 하나를 쓰지 않음. 모르는 이름이면 가능한 이름을 출력하고 종료함

```sh
DEMO_MUTATION=status-items go run ./cmd/demo --addr 127.0.0.1:18080 --version v1
```
