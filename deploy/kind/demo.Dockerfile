# 빌드 컨텍스트는 정적 빌드한 demo 실행 파일을 담은 저장소 밖의 임시 폴더다.
FROM scratch
COPY demo /demo
USER 65532:65532
ENTRYPOINT ["/demo"]
