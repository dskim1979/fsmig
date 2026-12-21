# MAKUS NEXUS NAS (nexus-nas) — 크로스 플랫폼 파일 시스템 마이그레이션 도구

NAS/파일 서버 데이터를 **scan → copy → sync → verify** 순서로 이전하는 단일 바이너리 도구입니다.
Linux, AIX, Solaris/illumos, FreeBSD, macOS, Windows에서 같은 명령어로 동작합니다.
외부 의존성이 없으므로 바이너리 하나만 복사하면 바로 실행할 수 있습니다.

> 1.4.0부터 이름이 fsmig에서 nexus-nas로 바뀌었습니다. 실행 파일을 `fsmig`라는 이름으로 두어도 동작합니다. 자세한 내용은 [변경 이력](CHANGES.md)에 있습니다.

## 마이그레이션 절차

```sh
# 1. 사전 조사: 용량, 파일 수, 크기·수정 시각 분포, 큰 파일과 디렉터리
nexus-nas scan -report scan.html /mnt/old_nas/vol1

# 2. 베이스라인 복사 (중단해도 다시 실행하면 이어서 진행)
nexus-nas copy -acl -log copy.log -report copy.json /mnt/old_nas/vol1 /mnt/new_nas/vol1

# 3. 업무 중에 증분 동기화를 반복하고, 컷오버 직전에 마지막으로 한 번 더 실행
nexus-nas sync -acl -delete /mnt/old_nas/vol1 /mnt/new_nas/vol1

# 4. 검증 (-data: 바이트 단위 전체 비교)
nexus-nas verify -data -acl -report verify.html /mnt/old_nas/vol1 /mnt/new_nas/vol1
```

Windows(SMB)에서는 관리자 권한 또는 Backup Operators 그룹으로 실행합니다.

## 결과 보고서

`-report 파일.html`은 **한국어 HTML 보고서**를 만듭니다. 맨 위에 판정(정상·차이·오류)과 다음에 할 일을 보여 주고,
verify는 일치율과 원인별 차이, scan은 이관 준비 점검(Windows 비호환 이름, 긴 경로, 특수 파일 등)을 담습니다.
`-report-title`로 제목을 붙이고, 브라우저에서 인쇄하면 결과 보고서로 첨부할 수 있습니다.

| 정합성 검증 — 차이 발견 | 사전 조사 |
|---|---|
| [![verify 보고서](docs/images/verify-diff-top.png)](docs/images/verify-diff.png) | [![scan 보고서](docs/images/scan-top.png)](docs/images/scan.png) |

예시 보고서 6종(scan, copy, 차이가 있는 verify, sync, 최종 verify, 2노드 remote)과 전체 화면은 [docs/samples](docs/samples/README.md)에 있습니다.

```bat
nexus-nas.exe copy -acl -ads \\oldfs\share\dept \\newfs\share\dept
nexus-nas.exe verify -data -acl -ads \\oldfs\share\dept \\newfs\share\dept
```

## 기능

| 기능 | 내용 |
|---|---|
| 병렬 처리 | 디렉터리 탐색과 파일 복사를 각각 워커 풀로 병렬 처리(`-parallel`). 깊이 우선 큐로 대용량 트리에서도 메모리 사용이 일정 |
| 재개 / 멱등성 | 임시 파일에 쓴 뒤 rename. 중단돼도 불완전한 파일이 남지 않고, 재실행하면 완료된 파일은 건너뜀 |
| 증분 sync | 크기와 mtime으로 변경을 감지. 메타데이터만 바뀐 파일은 데이터를 다시 복사하지 않고 메타데이터만 갱신. `-delete`로 원본에서 삭제된 항목 반영. `-nodata`로 ACL·메타데이터만 동기화 |
| 검증 | 존재 여부, 유형, 크기, mtime, 권한, 소유자, ACL 비교. `-data`로 바이트 단위 비교. 대상에만 있는 항목도 보고. 다른 도구로 복사한 데이터도 검증 가능 |
| Unix 메타데이터 | mode(setuid/setgid/sticky 포함), uid/gid(root로 실행할 때), atime/mtime, 심볼릭 링크, 하드링크, sparse 파일. Linux에서는 `-acl`로 xattr 전체(POSIX ACL, NFSv4 ACL 포함) |
| Windows 메타데이터 | `-acl`: 보안 설명자(소유자, 그룹, DACL, SACL)를 그대로 복사. 상속 재계산이나 하위 전파가 없어 정확하고 빠름. 생성·수정·접근 시각, 파일 속성(읽기 전용, 숨김, 시스템, 보관). `-ads`: 대체 데이터 스트림 |
| Windows 권한 | SeBackup, SeRestore, SeSecurity 권한을 자동으로 켜서 ACL로 막힌 파일도 읽고 소유자를 보존. 권한이 부족하면 실행 시작 시 알려 줌 |
| 필터 | `-exclude "*.tmp"`, `-exclude "logs/2020/*"`, `-exclude "cache/"`(디렉터리만), 반복 지정 가능 |
| 리포트 | 콘솔 요약, `-report x.html`(한국어 보고서: 판정·조치 안내, 일치율, 원인별 차이, 오류 유형, 이관 준비 점검, 노드별 결과) / `x.json`, `nexus-nas report`(JSON→HTML 변환), `-log` 파일별 로그, `scan -index` 전체 카탈로그(JSONL.gz) |
| 안전장치 | `-dry-run`, 원본과 대상 경로가 겹치면 거부, Ctrl+C로 안전하게 중단 |
| 부하 제어 (QoS) | `-bwlimit 200M`(대역폭), `-files-per-sec 3000`(메타데이터 부하), `-schedule "Mon-Fri 08:00-19:00=100M/2000; 12:00-13:00=pause; *=0"`(요일·시간대별 자동 조절, 일시 정지), `-stop-at 07:30`/`-max-time 8h`(지정 시각에 안전하게 멈추고 다음 실행에서 이어서 진행) |
| 대용량 | 디렉터리를 1만 개씩 나눠 읽고 stat를 병렬 처리해, 한 디렉터리에 파일이 수백만 개여도 문제없음. 디렉터리 목록은 20만 개를 넘으면 디스크로 내려 메모리 사용이 일정. 실측: 파일 50만 개 copy 63초, 최대 메모리 61MB |
| ID 매핑 | `-idmap FILE`: Unix는 uid/gid와 POSIX ACL 항목 안의 ID까지 변환. Windows는 소유자·그룹·모든 ACE의 SID를 변환(도메인 이전). 확인할 수 없는 SID는 `fallback-owner`/`fallback-group`으로 대체. 예시: [examples/idmap.example](examples/idmap.example) |
| Windows/SMB 사전 점검 | `scan`이 대소문자만 다른 이름, 예약어(CON, AUX…), 금지 문자(`:?*` 등), 끝 공백·점을 찾아 보고. `copy`는 대상이 대소문자를 구분하지 않으면 충돌하는 이름을 덮어쓰지 않고 오류로 남김 |
| 이름 인코딩 변환 | `-name-charset cp949`: EUC-KR(CP949) 이름을 UTF-8만 받는 NAS로 옮길 때 대상에만 UTF-8 이름으로 만듦(원본은 읽기만 함). 이미 UTF-8인 이름은 그대로 두고, sync·verify도 같은 규칙으로 짝지어 비교. `scan`이 변환 불가·255바이트 초과·충돌 이름을 미리 보고. SMB 원본은 `mount -t cifs -o iocharset=utf8`로 해결 |
| 분산 실행 | `scan -plan-nodes N`이 하위 트리를 용량과 파일 수 기준으로 N개 노드에 균등 배분해 `plan.json` 생성. 각 서버에서 `-plan plan.json -node K`로 실행 |

종료 코드: `0` 정상, `1` 오류 발생, `2` verify에서 차이 발견, `3` 사용법 오류, `4` 원격 노드 실패(접속 불가·점검 실패), `5` 시간 제한으로 멈춤(다시 실행하면 이어서 진행), `130` 중단.
스크립트나 스케줄러에서 컷오버 조건으로 쓸 수 있습니다.

## 여러 서버로 분산 실행

### 자동 실행: `nexus-nas remote` (권장)

컨트롤러 한 대에서 명령 하나로 모든 서버를 실행합니다. 시스템의 `ssh`/`scp`를 그대로 쓰므로 `~/.ssh/config`, 키, 에이전트, 점프 호스트, known_hosts 검증이 모두 그대로 적용됩니다.

```sh
# 1. 계획 생성 (컨트롤러에서 원본이 보여야 합니다. 원본이 안 보이면 한 노드에서 scan 후 plan.json 을 가져오세요)
nexus-nas scan -plan-nodes 3 -plan-depth 2 -plan plan.json /mnt/src

# 2. 사전 점검만: OS/아키텍처 감지, 바이너리 배포, 경로·권한 확인 (아무것도 복사하지 않음)
nexus-nas remote -hosts hosts.txt -plan plan.json -check copy -acl /mnt/src /mnt/dst

# 3. 실행: 모든 노드 동시 실행 → 실패한 노드 재시도 → 마지막 sync → 리포트 통합
nexus-nas remote -hosts hosts.txt -plan plan.json -report run.html copy -acl -bwlimit 200M /mnt/src /mnt/dst

# 4. 검증도 같은 방식으로 나눠서 실행
nexus-nas remote -hosts hosts.txt -plan plan.json -report verify.html verify -data -acl /mnt/src /mnt/dst
```

형식: `nexus-nas remote [remote 옵션] 명령 [명령 옵션] SOURCE TARGET`. remote 옵션은 반드시 명령(copy/sync/verify)보다 앞에 둡니다.

| 단계 | 동작 |
|---|---|
| 감지 | Unix는 `uname`, Windows는 `PROCESSOR_ARCHITECTURE`로 OS와 아키텍처를 자동으로 판별합니다 |
| 배포 | 원격 바이너리의 SHA-256이 로컬과 다를 때만 `~/.nexus-nas/`(`-remote-dir`)에 업로드합니다. 모든 노드가 정확히 같은 빌드로 실행됩니다 |
| 점검 | 각 노드에서 `nexus-nas probe`로 원본을 읽을 수 있는지, 대상에 쓸 수 있는지, 권한이 있는지 확인합니다. 한 노드라도 문제가 있으면 **아무것도 복사하지 않고** 중단합니다(종료 코드 4) |
| 실행 | 모든 노드를 동시에 실행합니다. 출력에 `[n0]` 같은 노드 표시를 붙여 실시간으로 보여 주고, 노드별 로그를 `-out` 디렉터리에 저장합니다 |
| 재시도 | 연결이 끊기는 등 노드가 실패하면 `-retries`(기본 2)회 다시 실행합니다. 이미 복사된 파일은 건너뜁니다 |
| 마무리 | 모든 노드가 끝나면 노드 0에서 계획 없이 sync를 한 번 실행해 공유 상위 디렉터리를 정리합니다(`-no-final-sync`로 생략) |
| 리포트 | 각 노드의 리포트를 회수해 노드별 표와 통합 요약, `-report`(HTML/JSON)를 만듭니다 |
| 중단 | 컨트롤러에서 Ctrl+C를 누르면 원격 프로세스도 다음 진행 표시 시점(`-progress`, 기본 15초) 안에 정상 종료하고 임시 파일을 지웁니다. 같은 명령을 다시 실행하면 이어서 진행합니다 |

`-idmap` 파일은 자동으로 각 노드에 업로드됩니다. 계정 이름은 각 노드에서 해석되므로, Windows 노드는 자기 도메인 기준으로 SID를 찾습니다.
호스트 파일 형식은 [examples/hosts.example](examples/hosts.example)을 참고하세요.
ssh 포트나 키는 `-ssh-opt "-o Port=2222" -ssh-opt "-i ~/.ssh/mig_key"`로 지정합니다. scp에도 같이 적용되므로 `-p` 대신 `-o Port=`를 쓰세요.

Windows 노드에는 OpenSSH Server가 필요하고, 기본 셸이 cmd.exe여야 합니다(Windows 기본값). 관리자 또는 Backup Operators 계정을 권장합니다.

### 수동 실행

각 서버에서 직접 실행할 수도 있습니다.

```sh
nexus-nas copy -acl -plan plan.json -node 0 /mnt/src /mnt/dst    # 서버 A
nexus-nas copy -acl -plan plan.json -node 1 /mnt/src /mnt/dst    # 서버 B
nexus-nas copy -acl -plan plan.json -node 2 /mnt/src /mnt/dst    # 서버 C
nexus-nas sync -acl /mnt/src /mnt/dst                            # 모두 끝난 뒤 한 서버에서
```

계획을 만든 뒤 새로 생긴 디렉터리는 이름 해시로 노드가 정해지므로, 누락되지도 중복되지도 않습니다.
`-bwlimit`는 노드마다 따로 적용되므로 전체 상한은 노드 수 × 설정값입니다.

## 빌드

```sh
go test ./...
./build.sh          # dist/ 에 모든 플랫폼 바이너리와 SHA256SUMS 생성
```

## 현재 제약 (MVP)

- NFS↔SMB 교차 이전에서 POSIX 권한을 NTFS ACL로 바꾸는 변환은 없습니다. 같은 계열 안의 ID 매핑(uid→uid, SID→SID)만 지원하며, 교차 이전은 `-noperm`으로 데이터만 옮기고 대상의 상속 ACL을 씁니다.
- Linux 이외의 Unix에서는 xattr/ACL 복사를 지원하지 않습니다. AIX JFS2와 Solaris ZFS ACL은 cgo 네이티브 빌드와 해당 장비에서의 검증이 필요합니다.
- NFSv4 ACL(`system.nfs4_acl`)은 그대로 복사하지만, 그 안의 `user@domain` 이름은 `-idmap`으로 바꾸지 않습니다.
- Windows에서는 하드링크와 sparse 파일을 보존하지 않습니다. 정션(junction)은 경고를 남기고 건너뜁니다.
- 대소문자만 다른 파일 이름(Unix 원본에서 Windows 대상으로 갈 때)은 아직 감지하지 않습니다.
- `nexus-nas remote`의 Windows 노드는 cmd.exe를 기본 셸로 가정합니다. PowerShell을 기본 셸로 바꾼 서버는 아직 지원하지 않습니다.
- `nexus-nas remote`는 아직 실제 Windows·AIX·Solaris 노드에서 시험하지 않았습니다(Linux 노드는 실제 SSH로 검증).
