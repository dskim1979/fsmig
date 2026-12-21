# 예시 보고서

`make-samples.sh`가 가상의 부서 공유(한글 파일 이름, 약 1,400개 파일, 404 MiB)를 만들고
이관 절차를 처음부터 끝까지 실행해 만든 보고서입니다. 경로와 호스트 이름은 `/mnt/old_nas/dept`, `fileserver01`로 바꿨습니다.
HTML 파일을 내려받아 브라우저로 열면 실제 보고서를 볼 수 있습니다(목록 필터·검색 동작).

| 단계 | 상황 | 보고서 | 화면 |
|---|---|---|---|
| 1. 사전 조사 | Windows 비호환 이름 3개, 대소문자 충돌 1개, 366자 경로, FIFO, sparse 파일 | [scan.html](scan.html) · [json](scan.json) | [전체](../images/scan.png) |
| 2. 기준 복사 | 읽기 권한이 없는 폴더 1개 → 오류 1건(권한 거부) | [copy.html](copy.html) · [json](copy.json) | [전체](../images/copy.png) |
| 3. 정합성 검증 | 일부러 만든 차이 10건: 내용, 크기, 권한, 대상에 없음, 대상에만 있음 | [verify-diff.html](verify-diff.html) · [json](verify-diff.json) | [전체](../images/verify-diff.png) · [필터](../images/verify-diff-filter.png) |
| 4. 증분 동기화 | `sync -delete -checksum`으로 차이 복구 | [sync.html](sync.html) · [json](sync.json) | [전체](../images/sync.png) |
| 5. 최종 검증 | 일치율 100%, 내용까지 비교 → 전환 승인용 | [verify-ok.html](verify-ok.html) · [json](verify-ok.json) | [전체](../images/verify-ok.png) · [다크 모드](../images/verify-ok-dark.png) |
| 분산 복사 | 노드 2대 + 최종 sync (`nexus-nas remote`) | [remote.html](remote.html) · [json](remote.json) | [전체](../images/remote.png) |

## 정합성 검증 — 차이 발견

![verify 차이 발견](../images/verify-diff.png)

## 최종 정합성 검증 — 통과

![verify 통과](../images/verify-ok.png)

## 사전 조사

![scan](../images/scan.png)

## 다시 만들기

```sh
go build -o nexus-nas .
sh docs/samples/make-samples.sh ./nexus-nas /tmp/nexus-nas-samples   # 일반 계정으로 실행
```
