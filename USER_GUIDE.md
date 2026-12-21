# MAKUS NEXUS NAS 사용 설명서 (v1.4.0)

MAKUS NEXUS NAS(`nexus-nas`)는 NAS와 파일 서버의 데이터를 **조사(scan) → 복사(copy) → 증분 동기화(sync) → 검증(verify)** 순서로 이전하는 도구입니다.
Linux, AIX, Solaris, FreeBSD, macOS, Windows에서 같은 명령어로 동작하며, 실행 파일 하나만 있으면 됩니다.

---

## 1. 준비 (설치 필요 없음)

nexus-nas는 **설치하지 않는 단일 실행 파일**입니다. 라이브러리나 런타임이 필요 없으므로, 해당 OS용 파일 하나를 서버에 복사해서 바로 실행합니다.

### 배포 폴더 구성

```
nexus-nas-1.4.0/
├── nexus-nas-1.4.0-linux-amd64          Linux x86_64
├── nexus-nas-1.4.0-linux-arm64          Linux ARM64
├── nexus-nas-1.4.0-linux-ppc64le        Linux POWER
├── nexus-nas-1.4.0-linux-s390x          Linux on IBM Z
├── nexus-nas-1.4.0-aix-ppc64            AIX
├── nexus-nas-1.4.0-solaris-amd64        Solaris x86
├── nexus-nas-1.4.0-illumos-amd64        illumos (OmniOS 등)
├── nexus-nas-1.4.0-freebsd-amd64        FreeBSD
├── nexus-nas-1.4.0-darwin-amd64         macOS Intel
├── nexus-nas-1.4.0-darwin-arm64         macOS Apple Silicon
├── nexus-nas-1.4.0-windows-amd64.exe    Windows x64
├── nexus-nas-1.4.0-windows-arm64.exe    Windows ARM64
├── SHA256SUMS                       무결성 확인용
├── USER_GUIDE.md                    이 문서
├── README.md
└── examples/                        hosts, idmap 예시
```

어떤 파일인지 모르겠다면 Unix에서 `uname -sm`을 실행해 보세요.
`Linux x86_64`이면 linux-amd64, `Linux aarch64`이면 linux-arm64, `AIX`이면 aix-ppc64, `SunOS i86pc`이면 solaris-amd64입니다.

### Unix에서 실행

```sh
cp nexus-nas-1.4.0-linux-amd64 /tmp/nexus-nas     # 원하는 위치에, 원하는 이름으로 복사
chmod +x /tmp/nexus-nas
/tmp/nexus-nas version
```

이름을 바꾸지 않고 `./nexus-nas-1.4.0-linux-amd64 scan ...`처럼 그대로 실행해도 됩니다.
이 문서의 예시는 편의상 `nexus-nas`라고 적었습니다.

**fsmig(1.3.0 이하)를 쓰던 서버:** 실행 파일 이름이 `nexus-nas`로 바뀌었지만 명령과 옵션은 같습니다. `fsmig`를 부르는 기존 스크립트는 옛 이름으로 링크를 만들면 그대로 동작합니다.

```sh
ln -sf /usr/local/bin/nexus-nas /usr/local/bin/fsmig    # Windows는 nexus-nas.exe를 fsmig.exe로 복사
```

### Windows에서 실행

`nexus-nas-1.4.0-windows-amd64.exe`를 원하는 폴더에 복사합니다(필요하면 `nexus-nas.exe`로 이름을 바꿉니다).
그다음 **관리자 권한 명령 프롬프트**에서 실행합니다.

```bat
C:\tools\nexus-nas.exe version
```

### 여러 서버를 원격으로 실행할 때 (`nexus-nas remote`)

컨트롤러 서버에 **배포 폴더를 통째로 복사**하고, 그 폴더 안의 실행 파일로 `remote`를 실행합니다.

```sh
cd nexus-nas-1.4.0
./nexus-nas-1.4.0-linux-amd64 remote -hosts hosts.txt ...
```

`remote`는 같은 폴더에서 각 원격 서버의 OS에 맞는 실행 파일을 찾아, 원격 서버의 `~/.nexus-nas/`에 자동으로 복사한 뒤 실행합니다.
원격 서버에도 미리 설치할 것이 없습니다.

### 무결성 확인 (선택)

```sh
sha256sum -c SHA256SUMS --ignore-missing
```

---

## 2. 기본 마이그레이션 절차

예시: 기존 NAS `/mnt/old/vol1` → 새 NAS `/mnt/new/vol1` (두 볼륨 모두 이 서버에 NFS로 마운트된 상태)

### 1단계: 사전 조사

```sh
nexus-nas scan -report scan.html /mnt/old/vol1
```

- 전체 용량과 파일 수, 크기별·수정 시각별 분포, 큰 파일과 큰 디렉터리를 보여 줍니다.
- Windows/SMB로 옮길 때 문제가 될 이름(대소문자만 다른 이름, CON·AUX 같은 예약어, `: ? *` 같은 금지 문자)도 찾아냅니다.
- `scan.html`을 브라우저로 열면 보고서를 볼 수 있습니다. 이 단계는 데이터를 전혀 바꾸지 않습니다.

### 2단계: 베이스라인 복사

```sh
nexus-nas copy -acl -log copy.log -report copy.html /mnt/old/vol1 /mnt/new/vol1
```

- 전체 데이터를 병렬로 복사합니다. 권한, 시각, 심볼릭 링크, 하드링크, sparse 파일을 그대로 보존합니다.
- `-acl`을 주면 ACL과 확장 속성도 복사합니다.
- **중간에 끊겨도 같은 명령을 다시 실행하면 이어서 진행합니다.** 이미 끝난 파일은 건너뜁니다.
- 소유자(uid/gid)를 보존하려면 root로 실행해야 합니다.

### 3단계: 증분 동기화 (컷오버 전까지 반복)

```sh
nexus-nas sync -acl -delete /mnt/old/vol1 /mnt/new/vol1
```

- 바뀐 파일만 복사합니다. 권한만 바뀐 파일은 데이터를 다시 복사하지 않고 메타데이터만 갱신합니다.
- `-delete`를 주면 원본에서 지워진 항목을 대상에서도 지웁니다.
- 업무 시간에 돌릴 때는 `-bwlimit 200M`으로 대역폭을 제한하세요.
- 무엇이 바뀔지 먼저 보고 싶으면 `-dry-run`을 붙입니다.

### 4단계: 컷오버

1. 기존 NAS의 쓰기를 막습니다(공유를 읽기 전용으로 바꾸거나 서비스를 중지).
2. 마지막 sync를 실행합니다(변경분만 처리하므로 짧게 끝납니다).
3. 아래 5단계의 검증을 실행합니다.
4. 클라이언트의 마운트나 DNS를 새 NAS로 전환합니다.

### 5단계: 검증

```sh
nexus-nas verify -data -acl -report verify.html /mnt/old/vol1 /mnt/new/vol1
echo $?      # 0 이면 완전히 일치
```

- `-data`를 주면 파일 내용을 **바이트 단위**로 비교합니다. 빼면 크기·시각·권한만 비교하므로 빠릅니다.
- 대상에만 있는 파일, 빠진 파일, 내용이나 권한이 다른 파일을 보고서에 표시합니다.
- 다른 도구로 복사한 데이터도 검증할 수 있습니다.
- **`-data`에서만 `data` 차이가 나오면** 크기·시각은 같고 내용만 다른 파일입니다. 일반 sync는 크기·시각으로 비교하므로 이 파일을 고치지 않습니다. `nexus-nas sync -checksum 원본 대상`으로 내용까지 비교해 다시 복사하세요(verify -data만큼 시간이 걸립니다).
- FIFO·소켓·장치 파일은 copy가 경고를 남기고 건너뛰며, verify도 차이가 아닌 경고로만 표시합니다.
- 대상에 남은 `.fsmig-tmp-*` 파일(강제 종료된 복사의 흔적)은 "대상에만 있음"으로 보고합니다.

### 결과 보고서 (`-report`)

모든 명령은 `-report 파일.html`로 **한국어 HTML 보고서**를, `-report 파일.json`으로 스크립트용 JSON을 만듭니다.
`-report-title`로 보고서 제목을 붙이면 여러 차수의 보고서를 구분하기 쉽습니다.

```sh
nexus-nas verify -data -acl -report verify-1차.html -report-title "1차 검증 - 영업팀 NAS" /mnt/old/vol1 /mnt/new/vol1
```

| 영역 | 내용 |
|---|---|
| 판정 | 맨 위 색 띠: 초록(정상)·주황(시간 제한·중단)·빨강(차이·오류). 종료 코드와 **다음에 할 일**을 함께 표시 |
| 작업 정보 | 원본, 대상, 시작·종료 시각, 소요 시간, 실행 호스트, 버전 |
| 핵심 지표 | scan: 파일 수·용량·평균 크기·1년 넘게 안 바뀐 데이터 비율 / copy·sync: 복사 건수·전송 속도·처리 속도 / verify: **일치율**, 불일치·없음·대상에만 있음, 내용 비교량 |
| 이관 준비 점검 (scan) | 읽기 오류, 대소문자 충돌, Windows 비호환 이름, 260자 넘는 경로, 특수 파일, sparse 파일을 양호·주의·조치 필요로 판정 |
| 차이 목록 (verify) | 구분별·원인별(내용, 크기, 수정 시각, 권한, 소유자, ACL…) 집계와 전체 목록. 구분 선택과 경로 검색으로 걸러 볼 수 있음 |
| 오류 | 유형별 집계(권한 거부, 공간 부족, 작업 중 사라짐, 네트워크·NFS 등)와 유형별 조치 안내 |
| 노드별 결과 (remote) | 노드마다 상태, 소요 시간, 시도 횟수, 처리 건수 |
| 상세 집계·옵션 | 모든 집계 값과 실행 옵션을 한국어로 |

- 보고서는 파일 하나로 끝나며 인터넷 연결 없이 열립니다. 브라우저에서 인쇄(PDF 저장)하면 결과 보고서로 첨부할 수 있습니다.
- 목록은 종류별로 최대 10,000건까지 담습니다. 전체는 `-log` 파일에 있습니다.
- JSON 보고서는 나중에 HTML로 바꿀 수 있습니다: `nexus-nas report -title "제목" verify.json verify.html`. 원격 실행의 노드별 JSON(`nexus-nas-run-*/report-n0.json`)과 `summary.json`도 같은 방법으로 볼 수 있습니다.
- 예시 보고서와 화면: [docs/samples](docs/samples/README.md)

---

## 3. Windows (SMB) 마이그레이션

Windows 서버에서 **관리자** 또는 **Backup Operators** 계정으로 실행합니다.
nexus-nas가 Backup·Restore 권한을 자동으로 켜므로, ACL 때문에 읽을 수 없는 파일도 복사하고 소유자도 보존합니다.

```bat
nexus-nas scan -report scan.html \\oldfs\dept
nexus-nas copy -acl -ads -log copy.log \\oldfs\dept \\newfs\dept
nexus-nas sync -acl -ads -delete \\oldfs\dept \\newfs\dept
nexus-nas verify -data -acl -ads -report verify.html \\oldfs\dept \\newfs\dept
```

- `-acl`: 보안 설명자(소유자, 그룹, DACL, SACL)를 원본 그대로 복사합니다.
- `-ads`: NTFS 대체 데이터 스트림을 복사합니다.
- 생성·수정·접근 시각과 파일 속성(읽기 전용, 숨김, 시스템, 보관)은 항상 보존합니다.
- 실행을 시작하면 어떤 권한이 켜졌는지 `note: privileges: SeBackup=true ...`로 알려 줍니다. `false`가 있으면 계정 권한을 확인하세요.

### 도메인이 바뀌는 경우 (SID 매핑)

기존 도메인 계정을 새 도메인 계정으로 바꿔서 ACL을 복사합니다.

```bat
nexus-nas copy -acl -idmap sidmap.txt \\oldfs\dept \\newfs\dept
```

`sidmap.txt` 예시:

```
account OLDCORP\alice            NEWCORP\alice
account "OLDCORP\Domain Users"   "NEWCORP\Domain Users"
sid     S-1-5-21-111-222-333-1105  S-1-5-21-444-555-666-2201
fallback-owner NEWCORP\svc-migration     # 확인할 수 없는(삭제된) 소유자를 대신할 계정
```

verify에도 같은 `-idmap`을 주면 변환된 값을 기준으로 비교합니다.

---

## 4. 파일 이름 인코딩이 다른 경우 (EUC-KR → UTF-8)

오래된 NAS에는 파일·디렉터리 이름이 EUC-KR(CP949) 바이트로 저장된 경우가 많습니다. 최신 NAS가 UTF-8 이름만 받으면 그 이름을 그대로 만들 수 없어서 복사가 실패하거나 이름이 깨집니다.
파일 **내용**은 바이트 그대로 복사되므로 상관없고, 문제는 **이름**뿐입니다. 어느 방법이든 **원본은 바꾸지 않습니다.**

### 원본을 읽기 전용으로 마운트하기

원본이 바뀌면 안 되는 경우 원본을 읽기 전용(`ro`)과 `noatime`으로 마운트하세요. 그러면 어떤 도구로든 원본에 쓸 수 없고, 파일을 읽어도 접근 시각이 바뀌지 않습니다.
`-preserve-atime`은 쓰지 마세요. 읽은 뒤 접근 시각을 되돌리는 동작 자체가 원본에 쓰기라서 원본의 변경 시각(ctime)이 바뀝니다.

### SMB로 마운트하는 원본: `iocharset=utf8`

SMB(CIFS)는 서버가 이름을 유니코드로 바꿔 보내므로 nexus-nas에서 할 일이 없습니다.
기존 NAS의 SMB 공유를 Linux에서 다음처럼 마운트하고 그 경로를 원본으로 씁니다. `-name-charset`은 주지 않습니다.

```sh
mount -t cifs -o ro,iocharset=utf8,username=migr //oldnas/dept /mnt/old_nas
nexus-nas scan -report scan.html /mnt/old_nas
```

- 기존 NAS의 SMB 설정에서 Unix 쪽 문자셋이 CP949(EUC-KR)로 되어 있어야 이름이 바르게 나옵니다(Samba는 `unix charset = CP949`).
- Windows 서버에서 `\\oldnas\dept`로 직접 읽어도 마찬가지로 유니코드 이름이 나옵니다.
- `scan` 보고서의 "UTF-8이 아닌 이름"이 0이면 이름이 바르게 넘어오고 있는 것입니다.

### NFS로 마운트하는 원본: `-name-charset cp949`

NFS는 이름 바이트를 그대로 넘기므로 nexus-nas가 복사하면서 바꿉니다.

```sh
mount -o ro,noatime oldnas:/vol/dept /mnt/old_nas          # 원본: 읽기 전용
mount newnas:/vol/dept /mnt/new_nas

# 1. 사전 점검: 바꿀 이름, 바꿀 수 없는 이름, 255바이트 초과, 충돌을 미리 확인
nexus-nas scan -name-charset cp949 -report scan.html /mnt/old_nas

# 2. 복사, 증분 동기화, 검증: 모든 명령에 같은 -name-charset
nexus-nas copy   -name-charset cp949 -acl -report copy.html /mnt/old_nas /mnt/new_nas
nexus-nas sync   -name-charset cp949 -acl -delete /mnt/old_nas /mnt/new_nas
nexus-nas verify -name-charset cp949 -acl -data -report verify.html /mnt/old_nas /mnt/new_nas
```

- **원본 이름은 읽기만 합니다.** UTF-8로 바꾼 이름은 대상에만 만듭니다.
- **이미 UTF-8인 이름은 그대로 둡니다.** 한 공유 안에 두 인코딩이 섞여 있어도 됩니다.
- `cp949`와 `euc-kr`은 같은 뜻입니다. Windows에서 만든 확장 한글(똠, 햏 등)도 바꿉니다.
- 심볼릭 링크가 가리키는 경로도 같은 규칙으로 바꿉니다. 하드링크는 그대로 유지합니다.
- `sync`와 `verify`는 원본 이름을 같은 규칙으로 바꿔 대상과 짝지어 비교합니다. `-delete`가 바꾼 이름을 "원본에 없음"으로 보고 지우는 일은 없습니다.
- **`copy`, `sync`, `verify`에 모두 같은 값을 주세요.** `verify`에서 빼면 바꾼 이름이 전부 "대상에 없음"과 "대상에만 있음"으로 나옵니다.
- `nexus-nas remote`에서는 명령 옵션에 넣으면 모든 노드에 전달됩니다.

다음 이름은 대상에 만들 수 없으므로 건너뛰고 **오류**(유형: 이름 인코딩)로 남깁니다. `verify`에서는 이유와 함께 "대상에 없음"으로 나옵니다.

| 경우 | 예 | 조치 |
|---|---|---|
| UTF-8도 CP949도 아닌 이름 | 깨진 바이트(`\xFF\xFE.txt`) | 대상에 이름을 정해 수동으로 복사 |
| 바꾸면 255바이트를 넘는 이름 | 한글은 2바이트에서 3바이트로 늘어남 | 대상에서 짧은 이름으로 수동 복사 |
| 바꾸면 같은 폴더의 다른 이름과 같아짐 | EUC-KR `보고서.txt`와 UTF-8 `보고서.txt`가 함께 있음 | 둘 중 하나를 다른 이름으로 수동 복사 |

보고서에는 "이름 변환" 절이 생기고, 바꾼 이름마다 대상 경로와 원본 이름이 나란히 나옵니다. UTF-8이 아닌 바이트는 `\xB0\xA1`처럼 16진수로 표시됩니다. 전환 뒤 "예전 이름이 뭐였냐"는 문의에 이 표를 쓰세요.
로그 파일(`-log`)에는 `NAME 대상경로 <- 원본이름` 줄로 남습니다.

---

## 5. Unix 계정 번호가 바뀌는 경우 (UID/GID 매핑)

```sh
sudo nexus-nas copy -acl -idmap uidmap.txt /mnt/old /mnt/new
```

```
uid   1001  2001
gid   100   500
user  oldadmin  newadmin
uid   *     65534        # 규칙이 없는 uid 는 모두 nobody 로
```

파일 소유자뿐 아니라 **POSIX ACL 항목 안의 uid/gid까지** 함께 바꿉니다.
전체 예시는 `examples/idmap.example`에 있습니다.

---

## 6. 여러 서버로 나눠서 빠르게 이전하기

데이터가 많을 때는 여러 서버(마이그레이션 호스트)가 작업을 나눠서 동시에 복사합니다.
조건은 모든 서버가 원본과 대상을 **같은 경로로 마운트**하고 있는 것입니다. 경로가 다르면 호스트 파일에서 서버별로 지정할 수 있습니다.

### 준비

1. **SSH 키로 접속되게 합니다.** 컨트롤러에서 `ssh migrator@host01 true`가 비밀번호를 묻지 않고 성공해야 합니다.
2. **호스트 파일을 만듭니다.** 한 줄이 한 서버이며, 줄 순서가 노드 번호입니다.

```
# hosts.txt
migrator@mover01
migrator@mover02
migrator@mover03      src=/mnt/oldnas/vol1 dst=/mnt/newnas/vol1
```

### 실행

```sh
# 1. 작업 계획: 원본 아래 2단계 깊이의 디렉터리를 3대에 용량 기준으로 균등 배분
nexus-nas scan -plan-nodes 3 -plan-depth 2 -plan plan.json /mnt/old/vol1

# 2. 사전 점검 (복사하지 않음): OS 감지, 바이너리 자동 배포, 경로와 권한 확인
nexus-nas remote -hosts hosts.txt -plan plan.json -check copy -acl /mnt/old/vol1 /mnt/new/vol1

# 3. 분산 복사: 동시 실행 → 실패한 노드 재시도 → 마지막 sync → 리포트 통합
nexus-nas remote -hosts hosts.txt -plan plan.json -report copy.html copy -acl /mnt/old/vol1 /mnt/new/vol1

# 4. 이후 증분 동기화와 검증도 같은 방식
nexus-nas remote -hosts hosts.txt -plan plan.json sync -acl -delete /mnt/old/vol1 /mnt/new/vol1
nexus-nas remote -hosts hosts.txt -plan plan.json -report verify.html verify -data /mnt/old/vol1 /mnt/new/vol1
```

- **remote 옵션의 위치:** `-hosts`, `-plan`, `-report` 같은 remote 옵션은 copy/sync/verify **앞에**, 복사 옵션은 **뒤에** 둡니다.
- **진행 상황:** 화면에 `[n0]`, `[n1]` 같은 노드 표시와 함께 실시간으로 나옵니다. 노드별 로그와 리포트는 `nexus-nas-run-<시각>/` 디렉터리에 저장됩니다.
- **실패와 중단:** 실패한 노드는 자동으로 두 번까지 다시 실행합니다(`-retries`). Ctrl+C를 누르면 원격 작업도 15초 안에 정리되고, 같은 명령을 다시 실행하면 이어서 진행합니다.
- **SSH 포트와 키:** `-ssh-opt "-o Port=2222" -ssh-opt "-i ~/.ssh/mig_key"`처럼 지정합니다.
- **Windows 노드:** OpenSSH Server가 설치돼 있어야 하고, 기본 셸이 cmd.exe(Windows 기본값)여야 합니다.

ssh를 쓸 수 없는 환경이라면 각 서버에서 직접 `nexus-nas copy -plan plan.json -node 0 ...`(서버마다 0, 1, 2)을 실행한 뒤, 한 서버에서 `nexus-nas sync`를 한 번 실행하면 됩니다.

---

## 7. 부하 제어: 대역폭, 파일 수, 시간대 스케줄, 종료 시각

운영 중인 NAS에 부담을 주지 않도록 속도를 조절합니다. scan, copy, sync, verify에 모두 쓸 수 있고, `nexus-nas remote`로 실행하면 각 노드에 그대로 전달됩니다.

| 옵션 | 기능 | 예시 |
|---|---|---|
| `-parallel N` | 동시 작업 수 (멀티스레드) | `-parallel 32` |
| `-bwlimit RATE` | 초당 전송량 상한 | `-bwlimit 200M` |
| `-files-per-sec N` | 초당 처리 파일 수 상한. NAS 메타데이터 부하를 보호 | `-files-per-sec 3000` |
| `-schedule "규칙"` | 요일·시간대별로 속도를 자동으로 바꿈. 실행 중에도 적용 | 아래 참고 |
| `-stop-at HH:MM` | 지정 시각에 안전하게 멈춤 | `-stop-at 07:30` |
| `-max-time 기간` | 지정 시간이 지나면 안전하게 멈춤 | `-max-time 8h` |

### 시간대별 QoS 스케줄

```sh
nexus-nas sync -acl -delete \
  -schedule "Mon-Fri 08:00-19:00=100M/2000; Mon-Fri 12:00-13:00=pause; Sat,Sun 00:00-24:00=1G; *=0" \
  /mnt/old /mnt/new
```

| 규칙 | 의미 |
|---|---|
| `Mon-Fri 08:00-19:00=100M/2000` | 평일 업무 시간: 100 MiB/s, 초당 2,000개 |
| `Mon-Fri 12:00-13:00=pause` | 평일 점심시간: 일시 정지 |
| `Sat,Sun 00:00-24:00=1G` | 주말: 1 GiB/s |
| `22:00-06:00=0` | 매일 밤(자정을 넘는 구간): 무제한 |
| `*=0` | 어떤 규칙에도 해당하지 않을 때: 무제한 |

- **규칙 순서:** 위에서부터 **처음 맞는 규칙**이 적용됩니다. 점심 정지처럼 좁은 구간을 넓은 구간보다 앞에 두세요.
- **속도 값:**
  - `100M`: 대역폭
  - `100M/2000`: 대역폭/초당 파일 수
  - `/2000`: 초당 파일 수만
  - `0` 또는 `unlimited`: 무제한
  - `pause`: 일시 정지
- **요일:** `Mon`~`Sun` 또는 `월`~`일`을 씁니다. 범위(`Mon-Fri`)와 목록(`Sat,Sun`)을 쓸 수 있습니다.
- **시각 기준:** 실행하는 서버의 현지 시각입니다.
- **속도 변경 알림:** 속도가 바뀔 때마다 `qos 08:00: bandwidth 100.0 MiB/s, 2000 files/s`처럼 화면과 로그에 남습니다.

### 작업 시간 창 운영 예시

야간에만 복사하고 아침 7시 30분에 멈춘 뒤, 다음 날 밤에 이어서 진행합니다.

```sh
# crontab: 매일 20:00 시작, 07:30 자동 종료. 다음 날 이어서 진행
0 20 * * *  nexus-nas sync -acl -delete -stop-at 07:30 -log /var/log/nexus-nas.log /mnt/old /mnt/new
```

시간 제한으로 멈추면 종료 코드는 **5**입니다. 진행 중이던 파일은 정리되고, 다시 실행하면 이어서 진행합니다.

---

## 8. 대용량 환경 (파일 수억 개, 초대형 디렉터리)

- **디렉터리 읽기:** 디렉터리는 1만 개씩 나눠 읽고, 파일 정보 조회는 병렬로 처리합니다. 한 디렉터리에 파일이 수백만 개 있어도 메모리를 많이 쓰지 않습니다.
- **원본 이름 목록:** 한 디렉터리의 원본 이름 목록은 20만 개까지만 메모리에 둡니다. 그보다 크면 삭제 대상인지 확인할 때 원본을 직접 조회하는 방식으로 자동 전환합니다.
- **디렉터리 목록:** 복사 뒤 시각·권한을 맞추기 위한 디렉터리 목록은 20만 개를 넘으면 임시 디스크로 내려갑니다. 위치는 `TMPDIR`(Unix) 또는 `TMP`(Windows)로 지정합니다.
- **멀티스레드:** 원격 NAS는 왕복 지연이 크므로, 작은 파일이 많으면 `-parallel`을 32~64로 높이세요.
- **여러 서버:** 그래도 느리면 6장의 `nexus-nas remote`로 서버 여러 대에 나눕니다.

**실측 (Linux VM, CPU 8코어, 로컬 디스크, 파일 50만 개, 그중 한 디렉터리에 20만 개)**

| 작업 | 시간 | 최대 메모리 |
|---|---|---|
| scan | 1.4초 | 52 MB |
| copy (전체 복사) | 63초 (초당 약 7,900개) | 61 MB |
| sync (변경 없음) | 2.0초 | 34 MB |
| sync -delete (1,000개 삭제 반영) | 2.3초 | 42 MB |
| verify -data | 6.7초 | 87 MB |

실제 속도는 NAS 성능과 네트워크에 따라 달라집니다. 먼저 `scan`으로 규모를 확인하고, 일부 디렉터리로 시험 복사해서 속도를 측정해 보세요.

---

## 9. 옵션 요약

### 공통

| 옵션 | 설명 |
|---|---|
| `-parallel N` | 동시 작업 수 (기본: CPU 수 × 2, 8~64) |
| `-exclude 패턴` | 제외할 항목. 반복해서 지정할 수 있습니다. `"*.tmp"`(이름), `"logs/2020/*"`(경로), `"cache/"`(디렉터리만) |
| `-log 파일` | 파일 단위 상세 로그 |
| `-report 파일` | 결과 보고서. `.html`(한국어, 사람용) 또는 `.json`(스크립트용) |
| `-report-title 제목` | 보고서 맨 위 제목 (예: `"1차 이관 - 영업팀 NAS"`) |
| `-name-charset cp949` | 원본 이름이 EUC-KR(CP949)일 때 대상에 UTF-8 이름으로 만듦. scan·copy·sync·verify에 모두 같은 값 (4장) |
| `-progress 10s` | 진행 표시 간격. `0`이면 끕니다 |
| `-v` | 모든 작업과 차이점을 화면에 출력 |
| `-bwlimit`, `-files-per-sec`, `-schedule`, `-stop-at`, `-max-time` | 부하 제어 (7장) |

### copy / sync

| 옵션 | 설명 |
|---|---|
| `-acl` | ACL 복사. Unix는 xattr 전체(POSIX·NFSv4 ACL 포함), Windows는 보안 설명자 |
| `-ads` | NTFS 대체 데이터 스트림 (Windows) |
| `-idmap 파일` | uid/gid, SID 변환 |
| `-noperm` | 권한·소유자·속성을 적용하지 않음 (NFS→SMB처럼 프로토콜이 다를 때) |
| `-noowner` | root로 실행해도 uid/gid는 보존하지 않음 |
| `-preserve-atime` | 원본을 읽은 뒤 원본의 접근 시각을 되돌림. 원본에 쓰기가 일어나 ctime이 바뀌므로, 원본을 건드리면 안 될 때는 쓰지 말고 `ro,noatime`으로 마운트 |
| `-mtime-window 2s` | 시각 오차를 허용 (FAT 계열이나 일부 SMB) |
| `-dry-run` | 바꿀 내용만 보여 주고 대상에는 아무것도 쓰지 않음 |
| `-delete` | (sync 전용) 원본에서 지워진 항목을 대상에서도 삭제 |
| `-nodata` | (sync 전용) 데이터는 복사하지 않고 권한·ACL만 맞춤 |
| `-checksum` | (sync 전용) 크기·시각이 같은 파일도 내용을 비교해 다르면 다시 복사 |

### verify

| 옵션 | 설명 |
|---|---|
| `-data` | 바이트 단위 내용 비교 |
| `-acl`, `-ads`, `-idmap`, `-noperm`, `-noowner`, `-mtime-window` | copy와 같은 기준으로 비교 |
| `-noextra` | 대상에만 있는 항목은 보고하지 않음 |

### scan

| 옵션 | 설명 |
|---|---|
| `-index 파일.jsonl.gz` | 모든 항목의 목록(카탈로그) 저장 |
| `-top N` | 상위 목록 개수 |
| `-plan-nodes N`, `-plan-depth D`, `-plan 파일` | 분산 작업 계획 생성 |

### remote

| 옵션 | 설명 |
|---|---|
| `-hosts 파일` | 호스트 파일, 또는 `a@x,b@y`처럼 쉼표로 구분한 목록 |
| `-plan 파일` | 작업 계획 (호스트가 2대 이상이면 필수) |
| `-check` | 점검만 하고 종료 |
| `-retries 2`, `-retry-wait 15s` | 재시도 횟수와 간격 |
| `-no-final-sync` | 마지막 sync 생략 |
| `-out 디렉터리` | 노드별 로그와 리포트 저장 위치 |
| `-remote-dir 디렉터리` | 원격 작업 디렉터리 (기본 `~/.nexus-nas`) |
| `-bin-dir 디렉터리` | 다른 플랫폼용 바이너리 위치 |
| `-ssh`, `-scp`, `-ssh-opt` | ssh 클라이언트와 옵션 |

### 기타 명령

```sh
nexus-nas probe /mnt/src /mnt/dst      # 이 서버에서 경로 접근과 권한 점검
nexus-nas report verify.json verify.html   # JSON 보고서를 한국어 HTML 보고서로 변환 (-title 로 제목 지정)
nexus-nas version
nexus-nas help
```

---

## 10. 종료 코드 (스크립트·스케줄러용)

| 코드 | 의미 |
|---|---|
| 0 | 정상 (verify는 완전히 일치) |
| 1 | 일부 파일에서 오류 발생. 로그를 확인한 뒤 다시 실행 |
| 2 | verify에서 차이 발견 |
| 3 | 사용법 오류 |
| 4 | 원격 노드 실패 (접속 불가, 점검 실패) |
| 5 | `-stop-at`/`-max-time`으로 멈춤. 다시 실행하면 이어서 진행 |
| 130 | 사용자가 중단 |

컷오버 스크립트 예시:

```sh
nexus-nas sync -acl -delete "$SRC" "$DST" || exit 1
nexus-nas verify -data -acl "$SRC" "$DST" && echo "검증 완료, 전환 가능"
```

---

## 11. 테스트 방법

배포 폴더의 `test/acceptance.sh`가 복사, 증분 동기화, 검증, 손상 탐지, QoS, 분산 계획을 자동으로 시험합니다(Unix 전용).

```sh
sh test/acceptance.sh ./nexus-nas-1.4.0-linux-amd64 /tmp/nexus-nas-acc
```

- 항목마다 PASS/FAIL을 출력하고, 실패가 하나라도 있으면 종료 코드 1을 돌려줍니다.
- 지정한 작업 폴더만 사용합니다(실행할 때마다 지우고 새로 만듭니다).
- root로 실행하면 소유자 보존, `setfacl`이 있으면 POSIX ACL 복사와 `-idmap` ACL 변환도 시험합니다.
- 강제 종료(kill -9) 뒤 정리 시험이 있어서 전체 시간은 30초 정도 걸립니다.
- 정상이면 마지막 줄이 `0 failed`입니다. 항목 수는 환경에 따라 다릅니다.

| 실행 환경 | 항목 수 |
|---|---|
| Linux, root, `setfacl` 있음 | 50 |
| Linux, 일반 계정, `setfacl` 있음 | 49 |
| AIX·Solaris 등, root (`setfacl` 없음) | 44 |
| 일반 계정, `setfacl` 없음 | 43 |
- `NEXUS_NAS_SSH_HOST=user@host`를 주면 `remote -check`도 시험합니다.

## 12. 문제 해결

| 증상 | 조치 |
|---|---|
| `not running as root: file ownership is not preserved` | 소유자를 보존하려면 `sudo`로 실행합니다 |
| `SeBackupPrivilege not held` (Windows) | 관리자 권한 명령 프롬프트에서 실행하거나 Backup Operators 그룹에 추가합니다 |
| `skipped: name differs only by case` | 대상(SMB)이 대소문자를 구분하지 않습니다. 원본에서 이름을 바꾼 뒤 sync합니다. `scan`으로 미리 찾을 수 있습니다 |
| `invalid or incomplete multibyte`, `illegal byte sequence` | 원본 이름이 EUC-KR이라 UTF-8 전용 대상이 거부했습니다. NFS 원본이면 `-name-charset cp949`, SMB 원본이면 `iocharset=utf8` 마운트 (4장) |
| `skipped: ... after conversion`, `not valid cp949` | `-name-charset`으로도 만들 수 없는 이름입니다. 4장의 표를 보고 대상에 수동으로 만듭니다(원본은 바꾸지 않음) |
| sync할 때마다 `meta(mode)`가 반복됨 | NFS→SMB처럼 프로토콜이 다르면 `-noperm`을 사용합니다 |
| 매번 mtime이 다르다고 나옴 | 대상의 시각 정밀도가 낮습니다. `-mtime-window 2s`를 사용합니다 |
| 대상에 `.fsmig-tmp-*` 파일이 남음 | 강제 종료(kill -9)된 흔적입니다. verify가 "대상에만 있음"으로 보고하고, `sync -delete`가 정리합니다(마지막으로 쓰인 지 5초가 지난 것만) |
| verify -data에서 `data` 차이가 계속 나옴 | 크기·시각이 같고 내용만 다른 파일입니다. `sync -checksum`으로 다시 복사합니다 |
| remote에서 접속 대기 시간을 줄이고 싶음 | `-ssh-opt "-o ConnectTimeout=5"`처럼 지정하면 기본값(15초) 대신 적용됩니다 |
| remote에서 `version mismatch` | 컨트롤러와 같은 버전의 바이너리를 `-bin-dir`로 지정합니다 |
| 업무 시간에 NAS 응답이 느려짐 | `-schedule`로 업무 시간대 속도와 초당 파일 수를 낮추고, `-parallel`도 줄입니다 |
| 작업이 아침까지 안 끝남 | `-stop-at 07:30`으로 멈추고 다음 날 같은 명령을 실행하면 이어서 진행합니다 |
| remote에서 `Permission denied (publickey)` | `ssh 호스트 true`가 비밀번호 없이 되도록 키를 등록합니다 |

---

## 13. 현재 버전의 제약

- **AIX와 Solaris의 ACL:** 아직 복사하지 않습니다. 권한, 소유자, 시각은 보존합니다.
- **NFS↔SMB 교차 이전:** POSIX 권한을 NTFS ACL로 자동 변환하지 않습니다. `-noperm`으로 데이터만 옮기고 대상의 상속 ACL을 쓰세요.
- **Windows의 하드링크·sparse 파일:** 보존하지 않습니다. 정션(junction)은 경고를 남기고 건너뜁니다.
- **remote의 Windows 노드:** 기본 셸이 cmd.exe인 경우만 지원합니다.
- **특수 파일:** FIFO, 소켓, 장치 파일은 복사하지 않습니다(경고만 남김).
- **분산 계획:** 논리 크기 기준으로 나누므로 sparse 파일이 많으면 노드 부하가 한쪽으로 치우칠 수 있습니다.
- **동시 실행:** `sync -delete`는 같은 대상에 다른 nexus-nas가 쓰고 있지 않을 때 실행하세요. 다른 실행이 일시 정지(pause) 중이면 그 임시 파일을 지울 수 있습니다.
- **실기 검증 범위:** Linux에서는 실제 데이터와 실제 SSH로 검증했습니다. Windows, AIX, Solaris 실기 검증은 아직입니다. 운영 데이터에 쓰기 전에 시험 볼륨으로 먼저 확인하세요.
