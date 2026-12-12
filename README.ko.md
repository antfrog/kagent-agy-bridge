# byo-cli-agents

[![Build](https://img.shields.io/github/actions/workflow/status/antfrog/byo-cli-agents/image.yaml?branch=main&label=build)](https://github.com/antfrog/byo-cli-agents/actions/workflows/image.yaml)
[![Lint](https://img.shields.io/github/actions/workflow/status/antfrog/byo-cli-agents/lint.yaml?branch=main&label=lint)](https://github.com/antfrog/byo-cli-agents/actions/workflows/lint.yaml)
[![GHCR](https://ghcr-badge.egpl.dev/antfrog/byo-cli-agents/latest_tag?label=ghcr&color=%23007ec6)](https://github.com/antfrog/byo-cli-agents/pkgs/container/byo-cli-agents)
[![Go Version](https://img.shields.io/github/go-mod/go-version/antfrog/byo-cli-agents)](go.mod)
[![License](https://img.shields.io/github/license/antfrog/byo-cli-agents)](LICENSE)

[English](README.md) | 한국어 | [日本語](README.ja.md)

OAuth로 로그인한 코딩 CLI를 Kubernetes에서 BYO(Bring Your Own) **A2A(Agent-to-Agent)** 에이전트로 실행하는 프로젝트입니다.

`byo-cli-agents`는 CLI 기반 에이전트를 A2A 텍스트 채팅 프로토콜로 제공합니다(현재 [kagent](https://kagent.dev/) BYO 에이전트 런타임과 연동되어 [Antigravity CLI (`agy`)](https://antigravity.google/docs/install/?tab=cli)를 ACP로 지원하며, 추가 OAuth CLI 백엔드를 확장할 예정입니다).

---

## 동작 방식

하나의 컨테이너 이미지가 **Actor**와 **Runner** 두 가지 역할로 동작합니다.

```mermaid
flowchart LR
    K["kagent (A2A)"] -->|"A2A 텍스트 채팅"| A["Actor (byo-cli-agents actor)"]
    A -->|"HTTP POST /v1/turn + 플레이스홀더 토큰"| E["Agent Substrate Egress"]
    E -->|"AGY_BRIDGE_TOKEN으로 치환"| R["Runner (byo-cli-agents runner)"]
    R -->|"stdin/stdout ACP 통신"| CLI["Antigravity CLI (/opt/agy/agy)"]
```

1. **Actor (`byo-cli-agents actor`)** — kagent의 BYO A2A 에이전트로 실행됩니다. A2A를 통해 텍스트 메시지를 받아 컨텍스트별 Antigravity 세션 ID를 관리하고, 각 대화 턴을 Runner로 전달합니다.
2. **Runner (`byo-cli-agents runner`)** — 프라이빗 네트워크에서 실행됩니다. 공유 Bearer 토큰을 검증한 뒤 `/opt/agy/agy acp`를 stdin/stdout으로 호출하고, Antigravity의 응답을 반환합니다.
3. **설치 스크립트 (`/usr/local/bin/install-agy`)** — Runner와 함께 init 컨테이너에서 실행됩니다. 파드 기동 시 Google 공식 릴리스 매니페스트에서 최신 Antigravity CLI를 조회하거나(`AGY_VERSION` 미지정 시) 지정한 버전을 다운로드하고, SHA-512 체크섬과 버전을 검증한 뒤 `/opt/agy/agy`에 설치합니다.

---

## 요구 사항

- **kagent**: `1.0.1`
- **Agent Substrate**: `1.0.0`
- **플랫폼**: `linux/amd64`
- **컨테이너 사용자**: UID/GID `1000:1000`으로 실행

---

## 배포 방법

### 1. Runner 배포

컨테이너 이미지를 **프라이빗 네트워크**에서 `runner` 인자와 함께 실행하세요.

- **Init 컨테이너**: 동일한 이미지의 엔트리포인트를 `/usr/local/bin/install-agy`로 실행합니다. init 컨테이너와 Runner 컨테이너 모두 `/opt/agy` 경로에 쓰기 가능한 공유 볼륨을 마운트하세요.
  - 기본값(`AGY_VERSION` 미지정 또는 `latest`)에서는 파드가 기동할 때마다 Google 공식 릴리스 매니페스트를 확인해 최신 Antigravity CLI를 설치하거나 업데이트합니다(`/opt/agy/agy`가 이미 목표 버전과 같으면 재다운로드를 생략합니다).
  - 특정 버전을 고정하려면 `AGY_VERSION`(예: `1.5.25-4542227695927296`)과 `AGY_SHA512`를 함께 설정하세요(사용자 지정 HTTPS 미러를 쓸 경우 `AGY_URL`도 지정할 수 있습니다).
- **쓰기 가능한 디렉터리**: Runner의 홈 디렉터리(`/home/agy`)와 작업 공간(`/tmp`)에 쓰기 가능한 스토리지를 마운트하세요(UID/GID `1000`이 쓸 수 있어야 합니다).
- **인증 토큰**: `AGY_BRIDGE_TOKEN` 환경 변수를 Kubernetes Secret으로 주입하세요(**32바이트 이상**이어야 합니다).
- **포트 및 헬스 체크**: Runner는 `8080` 포트에서 요청을 수신하며 `GET /readyz` 엔드포인트를 제공합니다(HTTP 서버가 정상 동작 중이면 `204` 반환).

### 2. Google 계정 로그인

Runner는 `/home/agy`에 저장된 Google 계정으로 Antigravity에 인증합니다. Runner 파드에서 계정 소유자 권한으로 로그인하세요.

```sh
kubectl exec -it deployment/agy -- env HOME=/home/agy /opt/agy/agy acp --login
```

*(위 명령의 `deployment/agy`는 실제 Runner Deployment 이름으로 바꿔서 실행하세요.)*

> **참고:** `/home/agy`가 초기화되거나 재생성되면 다시 로그인해야 합니다.

### 3. Actor (kagent BYO 에이전트) 배포

kagent BYO 에이전트에서 동일한 이미지를 `actor` 인자와 함께 사용하도록 설정하세요.

- **Runner URL**: `AGY_RUNNER_URL`에 Runner의 HTTP 오리진을 설정하세요(예: `http://agy-runner.default.svc.cluster.local:8080`).
- **Egress 정책**: Agent Substrate의 egress 정책을 구성하여, 해당 오리진으로 나가는 요청의 플레이스홀더 `Authorization` Bearer 헤더를 Runner의 `AGY_BRIDGE_TOKEN` Secret으로 치환하도록 설정하세요.
- **지침**: AgentTemplate에 `systemPrompt`를 설정하면 Actor가 각 대화의 첫 턴 메시지 앞에 해당 지침을 붙입니다(첫 턴에서는 지침과 메시지를 합해 최대 16 KiB).
- **마운트 경로**: Actor는 `/config`에서 kagent 부트스트랩 설정을 읽고, 컨텍스트별 Antigravity 세션 ID를 `/data/sessions`에 저장합니다. 기존 `/data/agy-session-id`를 사용하던 버전에서 업그레이드하면 기존 대화도 다음 턴부터 새 Antigravity 세션으로 시작합니다.

### 설정 요약

| 구성 요소 | 인자 / 엔트리포인트 | 환경 변수 | 볼륨 / 경로 | 네트워크 |
| --- | --- | --- | --- | --- |
| **Init 컨테이너** | `/usr/local/bin/install-agy` | `AGY_VERSION` (선택, 기본 `latest`), `AGY_SHA512` (선택; 과거 버전 고정 또는 `AGY_URL` 사용 시 필수), `AGY_URL` (선택) | `/opt/agy` (쓰기 가능, Runner와 공유) | Google로의 아웃바운드 HTTPS |
| **Runner** | `runner` | `AGY_BRIDGE_TOKEN` (Secret, 32바이트 이상) | `/opt/agy` (init에서 공유), `/home/agy` (쓰기 가능), `/tmp` (쓰기 가능) | `:8080` 수신 (`GET /readyz`, `POST /v1/turn`) |
| **Actor** | `actor` | `AGY_RUNNER_URL` | `/config` (kagent 부트스트랩), `/data` (세션 상태) | kagent A2A; Substrate를 통해 Runner 호출 |

---

## 보안 및 제한 사항

- **단일 계정 소유자 전용**: Runner는 로그인된 Google 계정을 사용합니다. 해당 계정 소유자만 접근할 수 있도록 권한을 제한하세요.
- **텍스트 전용**: 텍스트 메시지만 지원합니다(프롬프트 최대 16 KiB, 응답 최대 256 KiB, 턴당 타임아웃 2분).
- **한 번에 하나의 턴만 처리**: Runner는 동시에 하나의 요청만 처리하며, 중복 요청 시 HTTP `429`를 반환합니다.
- **Plan 모드**: Antigravity는 `plan` 모드로 실행되며, ACP 도구 및 권한 요청은 자동으로 거절됩니다.
- **이용 약관**: 컨테이너 이미지에는 이 런타임과 설치 스크립트만 포함되어 있으며, Antigravity CLI는 설치 스크립트가 Google에서 직접 다운로드합니다. Antigravity 사용에는 [Google 이용 약관](https://antigravity.google/terms)이 적용됩니다.

---

## 개발 및 릴리스

### 로컬 빌드 및 테스트

```sh
# 단위 테스트 실행
go test -mod=readonly ./...

# 컨테이너 이미지 빌드
docker buildx build --platform linux/amd64 --load -t byo-cli-agents:local .

# Antigravity CLI 설치 스크립트 스모크 테스트
docker run --rm --entrypoint /usr/local/bin/install-agy byo-cli-agents:local
```

### CI 및 이미지 배포

- **Pull Request 및 `main` 푸시** 시 `linux/amd64` 이미지 빌드, Go 테스트, CLI 설치 스모크 테스트, 린트 검사(`gofmt`, `go vet`, `shellcheck`)가 자동으로 실행됩니다.
- **릴리스**는 `main` 브랜치의 커밋에 `vMAJOR.MINOR.PATCH` 태그를 푸시하면 트리거됩니다. GitHub Actions가 저장소의 `GITHUB_TOKEN`을 사용해 `ghcr.io/antfrog/byo-cli-agents`에 이미지를 게시합니다.
- **메인테이너 체크리스트**:
  - `v*` 태그의 생성 및 수정 권한은 메인테이너로 제한하세요.
  - 첫 이미지 게시 후 GHCR 패키지를 공개(public)로 전환하세요.
  - 실제 배포 시에는 워크플로 요약(summary)에 출력된 이미지 다이제스트(`@sha256:...`)를 고정하여 사용하세요.

---

## 라이선스

이 프로젝트는 [Apache License 2.0](LICENSE) 하에 제공됩니다. 상업적 이용, 수정, 배포 모두 자유롭게 하실 수 있습니다.

이 프로젝트가 도움이 되었다면 커피 한 잔 사 주세요. ☕ 물론 완전히 선택 사항입니다!
