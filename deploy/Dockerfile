# 빌드 컨텍스트는 deploycheck 실행 파일과 expect/를 담은 저장소 밖의 임시 폴더다.
ARG HURL_IMAGE=ghcr.io/orange-opensource/hurl:8.1.0@sha256:f8aed33658ba793ed53c5a5b2e57cadd9ec9322c8b56c550652c1f4cbaa241c5
FROM ${HURL_IMAGE}
COPY deploycheck /usr/local/bin/deploycheck
COPY expect/ /expect/
USER 65532:65532
ENTRYPOINT ["/usr/local/bin/deploycheck"]
