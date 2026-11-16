# 맥 ↔ 탭 통신 규약 v2 초안

작성일: 2026-11-11 · 상태: 초안(Codex 2차 검토 반영, 테스트 벡터 작성 전) · 관련 문서: [설계 문서](design.md)

맥 송신 엔진(Claude Code 담당)과 Android 수신 앱(Codex 담당)이 따로 구현할 수 있도록 두 쪽 사이의 통신 형식을 정한다. 새 규약을 처음부터 만들지 않고, 원본 프로젝트의 규약(이하 v1)을 먼저 확인해 재사용할 부분을 남겼다.

- 기준 소스: [LukeLogix/android-display @ `c3650f0`](https://github.com/LukeLogix/android-display/tree/c3650f07969402310f76edd2b5c0b1ba3105d228)
- 이 문서의 바이트 형식·수치는 초안이다. 구현 중 측정 결과로 바뀔 수 있으며, 바꿀 때는 양쪽 담당자가 함께 이 문서를 고친다.

## 1. 기존 v1 규약 확인 결과

### 1.1 v1의 구성

| 경로 | 전송 | 형식 | 근거 |
| --- | --- | --- | --- |
| 기기 검색 | mDNS `_androidmac._tcp`, TXT `version=1.0` | — | `server/internal/discovery/mdns.go:7`, `client/.../discovery/NsdDiscovery.kt:18` |
| 제어 | TCP 9000 | 줄 단위 JSON. `ClientHello` → `ServerHello` → `ClientReady` 순서 | `server/internal/protocol/messages.go`, `server/internal/control/server.go:83-160` |
| 영상(Wi-Fi) | UDP, 탭이 임의 포트를 열고 `ClientReady`로 알림 | 17바이트 big-endian 헤더 + NAL 조각 | `server/internal/stream/packet.go:8-32` |
| 영상(USB) | `adb reverse` TCP | 4바이트 길이 + 같은 17바이트 헤더 + NAL | `server/internal/stream/tcp.go:28-34` |
| 터치·펜 | TCP, 별도 포트 | 34바이트 고정 이벤트 | `server/internal/touch/event.go:23-35` |

경로 앞의 `client/...`는 `client/app/src/main/java/com/androidmac/client/`의 줄임이다.

### 1.2 v1에서 확인한 사실

**제어**
- 메시지에 `type` 필드가 없고 순서로만 구분한다. 규약 버전 교환도 없다(mDNS TXT의 `version=1.0`뿐).
- 맥은 `ClientHello`의 `capabilities`·`codecs`를 사실상 보지 않는다. 코덱은 항상 `h264`, FPS는 60으로 고정해 응답한다(`control/server.go:103-124`).
- `ServerHello.streamPort`(기본 5001)는 쓰이지 않는다. 실제 UDP 대상은 탭이 `ClientReady.udpPort`로 알린 포트다(`cmd/server/main.go:129-131`).
- `Heartbeat` 구조체는 정의만 있고 보내는 곳이 없다. 맥은 제어 연결이 끊기는 것만으로 종료를 감지한다(`main.go:110-123`).
- 인증·암호화가 없다.

**영상**
- 패킷 단위가 **프레임이 아니라 NAL**이다. 인코더 콜백이 NAL 하나마다 `SendFrame`을 부르고, SPS·PPS도 각각 따로 보낸다(`main.go:244-258`). 비트스트림은 Annex-B(시작 코드 `00 00 00 01`)다(`encoder/encoder_bridge.m:14`).
- `Sequence`는 이름과 달리 **NAL마다 1 증가**하고, 같은 NAL의 조각은 같은 값을 쓴다(`packet.go:93-96`, `udp.go:36`). 패킷 단위 번호가 없어서 패킷 손실을 셀 수 없다.
- `Timestamp`는 주석에는 나노초 표시 시각이라고 적혀 있지만, 실제로는 **보내는 순간의 벽시계 마이크로초**다(`udp.go:37`). 캡처 시각이 아니다.
- 조각 하나의 페이로드는 최대 1,383바이트(UDP 페이로드 1,400바이트 − 헤더 17바이트)다.
- 탭은 조립 중인 NAL을 하나만 들고 있다가, 다른 `Sequence`가 오면 이전 것을 버린다(`client/.../service/DisplayService.kt:364-374`). 순서가 바뀌어 도착하면 정상 조각도 버려진다.
- 패킷은 한꺼번에 보내고 평탄화하지 않는다. 키프레임 요청 같은 탭 → 맥 피드백이 없다.

**입력**
- 좌표는 `SurfaceView` 전체 크기로 나눈 0~1 값이다(`client/.../DisplayActivity.kt:194-195`). 여백이 있으면 영상 영역과 어긋난다.
- 기울기는 탭에서 `sin(orientation)·sin(tilt)` 형태로 미리 변환해 보낸다(`DisplayActivity.kt:180-188`).
- 시각은 `System.currentTimeMillis()`(벽시계, 밀리초)다. `MotionEvent`의 실제 이벤트 시각이 아니고, historical samples도 보내지 않는다.
- 동작은 down·move·up 세 가지뿐이다. hover·proximity·버튼·cancel이 없고, cancel은 up으로 바꿔 보낸다(`DisplayActivity.kt:160-163`).
- 맥은 펜 down 때 proximity enter, up 때 proximity leave를 함께 만든다(`main.go:219-230`). 그래서 호버 상태를 표현할 수 없다.

### 1.3 재사용·변경·신규 분류

| 항목 | 판정 | v2에서의 처리 |
| --- | --- | --- |
| mDNS 서비스 타입 `_androidmac._tcp` | **재사용** | TXT에 `proto=2` 추가 |
| 제어 TCP 9000 + 줄 단위 JSON | **재사용** | 모든 메시지에 `type` 필드, `hello`에 `proto` 추가 |
| `Hello → 응답 → Ready` 3단계 | **재사용** | `Ready`를 "디코더 준비 완료" 신호로 의미를 넓힘 |
| 탭이 UDP 포트를 열고 알리는 방식 | **재사용** | 그대로 |
| big-endian 이진 헤더, 1,400바이트 UDP 페이로드 상한 | **재사용** | 그대로 |
| 조각 번호·조각 수로 조립하는 방식 | **재사용** | 단위를 NAL → 프레임으로 변경 |
| FrameType 값 `0x01` IDR, `0x02` P | **재사용** | `0x04` 비참조 P 추가. `0x10`·`0x11`(SPS·PPS 단독 패킷)은 폐지 |
| Annex-B 비트스트림 | **재사용** | 그대로 |
| 탭의 SPS·PPS 캐시 | **재사용** | 키프레임에 포함된 파라미터 세트에서 추출 |
| `Streamer` 인터페이스(UDP/TCP 교체) | **재사용** | 그대로 |
| 정규화 좌표(0~1), float32 필압 | **재사용** | 기준을 영상 영역으로 변경 |
| 17바이트 영상 헤더 | **변경** | 36바이트 v2 헤더(3장) |
| 34바이트 입력 이벤트 | **변경** | 12바이트 공통 헤더 + 40바이트 펜 샘플(4장). 손가락은 새 40바이트 `Touch`(4.6) |
| 입력 전송(TCP 하나) | **변경** | 상태 변화는 TCP, 이동은 UDP. 1단계에서는 TCP만 사용해도 됨 |
| 하트비트 | **신규 구현** | 정의만 있던 것을 실제로 주고받음 |
| 키프레임 요청·상태 보고·구성 변경 | **신규** | 제어 JSON 메시지 |
| 시계 오프셋 측정 | **신규** | UDP 핑(측정 전용) |
| 페어링·TLS | **신규** | 제어 채널 TLS 1.3 + 6자리 코드 페어링(6.5), 입력 TCP token(4.1). 영상 UDP는 아직 평문 |
| USB 영상 경로 | **보류** | 설계 문서 8장에 따라 선택 단계. `adb reverse`는 제어·입력 TCP 확인용으로만 남김 |

v1과의 하위 호환은 두지 않는다. 양쪽 앱을 모두 새로 배포하므로, `proto`가 2가 아닌 상대는 `error`로 거절한다.

## 2. 공통 규칙

- 정수·실수는 모두 **big-endian**이다. 실수는 IEEE 754 float32다.
- 시각은 모두 **마이크로초(µs) 단위의 단조 시계**다. 벽시계는 쓰지 않는다.
  - 맥: `mach_continuous_time()`을 µs로 변환한 값
  - 탭: `MotionEvent` 이벤트 시각과 같은 시간축(uptime, 깊은 절전 시간 제외)의 µs 값
    - 최소 지원은 Android 13(`minSdk 33`)이다. API 수준별 변환은 아래 표와 같고, historical samples에도 같은 규칙을 적용한다.

      | Android API | 펜 이벤트 시각 → µs | 현재 시각 → µs |
      | --- | --- | --- |
      | 33 | 밀리초 API(`getEventTime()` 등) × 1,000 | `System.nanoTime() / 1,000` |
      | 34 | 나노초 API(`getEventTimeNanos()` 등) ÷ 1,000 | `System.nanoTime() / 1,000` |
      | 35 이상 | 나노초 API ÷ 1,000 | `SystemClock.uptimeNanos() / 1,000` |

    - API 33의 이벤트 시각은 밀리초 정밀도다. 측정 기록에 API 수준을 함께 남긴다.
  - 두 기기의 시계는 서로 다르다. 다른 기기의 시각과 빼려면 5장의 오프셋을 써야 하며, 영상 수신 마감 계산에는 오프셋을 쓰지 않는다.
- `sessionId`(uint32): 맥이 연결마다 새로 정하는 세션 세대 번호다. 재연결하면 바뀐다. 다른 `sessionId`를 가진 패킷은 버린다.
- `configId`(uint16): 영상 구성과 좌표 변환의 버전이다. 해상도·코덱·회전·대상 화면·표시 영역 중 하나라도 바뀌면 1 증가한다. 65535 다음은 1이다(0은 "구성 없음").
- 포트 번호 중 9000(제어)만 고정이다. 나머지는 실행 때 정해 제어 메시지로 알린다.

## 3. 영상 패킷 v2

### 3.1 단위

한 번 인코딩한 프레임(access unit) 전체가 하나의 전송 단위다. 해당 프레임의 NAL을 모두 Annex-B로 이어 붙인 뒤, 1,364바이트 이하의 조각으로 나눈다. 키프레임은 앞에 파라미터 세트(H.264: SPS·PPS, HEVC: VPS·SPS·PPS)를 포함한다.

### 3.2 헤더(36바이트)

| 오프셋 | 크기 | 필드 | 설명 |
| ---: | ---: | --- | --- |
| 0 | 1 | `version` | `2` |
| 1 | 1 | `flags` | bit0 키프레임, bit1 파라미터 세트 포함, bit2~7 예약(0). FEC 등 확장에 사용 |
| 2 | 1 | `frameType` | `0x01` IDR, `0x02` 참조 P, `0x04` 비참조 P |
| 3 | 1 | 예약 | 0 |
| 4 | 4 | `sessionId` | 2장. 이전 세션의 패킷을 거르는 데 사용 |
| 8 | 4 | `frameId` | 인코딩한 프레임마다 1 증가. 구성이 바뀌어도 이어서 증가 |
| 12 | 4 | `packetSeq` | 보낸 영상 패킷마다 1 증가. 손실·순서 측정용 |
| 16 | 4 | `sendOffsetUs` | 프레임 전송 시작부터 이 조각을 보낼 계획 시각까지의 µs |
| 20 | 4 | `lastSendOffsetUs` | 같은 프레임의 마지막 조각의 계획 송신 오프셋(µs) |
| 24 | 2 | `configId` | 이 프레임이 속한 구성 |
| 26 | 2 | `packetIndex` | 프레임 안의 조각 번호(0부터) |
| 28 | 2 | `packetCount` | 프레임의 조각 수 |
| 30 | 6 | `captureTimeUs` | 맥 단조 시계 기준 캡처 시각(µs)의 하위 48비트. 측정용 |

- 4바이트 필드는 4의 배수 오프셋에 둔다.
- 조각 하나의 페이로드는 최대 1,364바이트다(UDP 페이로드 1,400바이트 − 헤더 36바이트).
- 조립 키는 `sessionId + configId + frameId`다.
- `sendOffsetUs`는 첫 조각이 0이고, 설계 문서 8장의 평탄화 속도로 계산한 계획값이다. 실제 송신이 늦어도 바꾸지 않는다. `lastSendOffsetUs`는 같은 프레임의 모든 조각에서 같은 값이다.
- `captureTimeUs` 48비트는 약 8.9년이 지나야 한 바퀴 돌므로 측정에 충분하다.
- 비참조 P(`0x04`)는 맥이 인코더 설정으로 비참조임을 확인할 수 있을 때만 쓴다. 확인할 수 없으면 모든 P를 `0x02`로 보낸다.

### 3.3 송신 규칙(맥)

- 한 프레임의 조각은 `sendOffsetUs` 계획에 맞춰 평탄화해 보낸다. 다음 프레임은 이전 프레임의 송신이 끝난 뒤 시작한다.
- 키프레임은 세션 시작, 구성 변경, 탭의 키프레임 요청 때만 만든다. 주기적으로 만들지 않는다.
- 새 구성으로 바꿀 때는 `active`(6.1)를 보낸 뒤, 새 `configId`의 IDR부터 보낸다.

### 3.4 수신 규칙(탭)

**조립**
- `sessionId`가 현재 세션과 다른 패킷은 버린다.
- 조립은 `sessionId + configId + frameId`별로 한다. 여러 프레임을 동시에 조립할 수 있어야 한다(v1처럼 하나만 들고 있지 않는다).
- 손실은 시간이 아니라 `packetSeq`로 판정한다(설계 문서 6장). 맥은 패킷에 보내는 순서대로 연속 번호를 매기고, 번호를 매긴 패킷을 버리지 않는다. 한 프레임의 조각은 `packetSeq − packetIndex`부터 연속이다.
  - 예상 전송 완료 시각 = 그 프레임에서 처음 받은 조각의 **탭 도착 시각** + (`lastSendOffsetUs` − 처음 받은 조각의 `sendOffsetUs`)
  - **순번 공백:** 아직 받지 못한 조각의 번호보다 큰 `packetSeq`를 이미 받았다. 공백을 처음 본 뒤 15ms(순서 뒤바뀜 유예)가 지나면 손실이다. 핫스팟 실측에서 5~7ms 늦게 순서가 바뀌어 도착한 패킷이 있었다.
  - **상한:** 공백이 없어도 예상 전송 완료 시각 + 100ms가 지나면 손실이다. 뒤 패킷이 오지 않는 꼬리 손실을 처리한다.
  - 순서대로 늦게만 오는 프레임은 상한까지 기다린다. 버리고 IDR을 받는 것보다 덜 멈춘다. 이전의 시간 마감(2ms, 이후 자동 조정 2~40ms)은 실측에서 손실 0건인데도 지연 급등(40ms 이상)마다 정상 프레임을 버려 폐기했다.
  - 동시에 조립하는 프레임은 최대 16개다(120fps에서 100ms ≈ 12프레임).

**디코더 공급 순서**
- 디코더에는 `frameId` 순서(인코딩 순서)대로만 넣는다. 탭은 다음에 넣을 번호 `nextFrameId`를 유지한다.
- 뒤 프레임이 먼저 완성되면, `nextFrameId` 프레임이 완성되거나 누락으로 판정될 때까지 기다린다.
- 프레임 N은 다음 중 하나일 때 **누락**으로 판정한다.
  - N의 조각을 하나 이상 받았고, 위의 순번 공백 또는 상한 조건을 만족한다.
  - N의 조각을 하나도 받지 못했고, N보다 뒤 프레임의 첫 조각이 도착한 뒤 순서 뒤바뀜 유예(15ms)만큼 지났다. 맥은 프레임을 차례로 보내므로(3.3), 뒤 프레임이 왔다면 N도 이미 보낸 것이다.
- 누락 프레임 처리:
  - 받은 조각의 `frameType`이 `0x04`(비참조 P)면 그 프레임만 건너뛰고 `nextFrameId`를 1 올린다.
  - `0x01`·`0x02`이거나, 조각을 하나도 받지 못해 종류를 알 수 없으면 **참조 프레임으로 간주**한다. 다음 IDR까지 디코더에 넣지 않고 `keyframeRequest`를 보낸다.
- 세션 시작과 구성 변경 직후에도 IDR을 기다리는 상태로 시작한다. IDR을 기다리는 동안 받은 P 프레임은 버린다. 새 IDR이 완성되면 그 `frameId`부터 다시 시작한다.
- 같은 세션에서 `frameId`가 `nextFrameId`보다 작은 프레임(이미 지나간 번호)은 버린다.

**구성·파라미터 세트**
- 현재 구성과 `configId`가 다른 프레임은 디코더에 넣지 않는다.
- 파라미터 세트 포함 프레임을 받으면 파라미터 세트를 떼어 캐시한다. 디코더를 (재)구성할 때 `BUFFER_FLAG_CODEC_CONFIG`로 먼저 넣는다.

## 4. 입력 메시지 v2

### 4.1 전송

| 메시지 | 목표 전송 | 1단계(펜 타블렛 우선 검증) |
| --- | --- | --- |
| `PenSamples`(이동·호버) | UDP, 맥의 입력 UDP 포트 | 입력 TCP 사용 가능 |
| `PenState`, `InputReset` | 입력 TCP | 입력 TCP |
| `TimePing`·`TimePong` | UDP | UDP |

TCP와 UDP 모두 같은 이진 형식을 쓴다. TCP에서는 공통 헤더의 `length`로 메시지 경계를 나눈다(v1의 고정 34바이트 읽기를 대체).

입력 TCP 연결은 접속 직후 `session` 메시지의 `inputToken`(16바이트, JSON에서는 base64)을 그대로 보낸다. 맥은 현재 세션의 token과 다르거나 5초 안에 오지 않으면 연결을 닫는다. UDP에는 token이 없으므로 맥은 UDP로 `TimePing`에만 응답하고 입력은 받지 않는다. UDP 이동 전송을 켜려면 메시지 인증을 먼저 붙인다.

### 4.2 공통 헤더(12바이트)

| 오프셋 | 크기 | 필드 | 설명 |
| ---: | ---: | --- | --- |
| 0 | 1 | `version` | `2` |
| 1 | 1 | `msgType` | 아래 표 |
| 2 | 2 | `length` | 헤더를 포함한 메시지 전체 바이트 수 |
| 4 | 4 | `sessionId` | 2장 |
| 8 | 2 | `configId` | 좌표 변환 버전. 펜 타블렛 모드는 영상 없이도 증가 |
| 10 | 2 | 예약 | 0 |

| `msgType` | 이름 | 내용 |
| --- | --- | --- |
| `0x01` | `PenSamples` | `count`(1B) + 예약(3B) + 펜 샘플 × `count` |
| `0x02` | `PenState` | `event`(1B) + 예약(3B) + `stateSeq`(uint32) + 펜 샘플 1개. 전체 60바이트 |
| `0x03` | `Touch` | 손가락 제스처 1건. 전체 40바이트(4.6) |
| `0x04` | `InputReset` | 본문 없음. 맥은 눌린 펜·버튼·손가락을 모두 해제 |
| `0x10` | `TimePing` | `t1`(int64, 탭 시각) |
| `0x11` | `TimePong` | `t1`, `t2`(맥 수신 시각), `t3`(맥 송신 시각), 각 int64 |

`PenState.event`: `1` proximity in, `2` down, `3` up, `4` cancel, `5` proximity out, `6` 버튼 변경.

`stateSeq`는 `PenState`마다 1 증가하는 별도 번호다. 위치 샘플의 `sampleSeq`와 번호 공간을 나눈다. `PenState`에 담긴 펜 샘플의 `sampleSeq`는 기록용이며 4.5의 중복 제거에 쓰지 않는다.

### 4.3 펜 샘플(40바이트)

| 오프셋 | 크기 | 필드 | 설명 |
| ---: | ---: | --- | --- |
| 0 | 4 | `strokeId` | uint32. 세션의 첫 획이 1이고 down마다 1 증가. 첫 down 전의 호버는 0. 호버 중에는 직전 획 번호를 유지하고 `contact` 플래그로 구분 |
| 4 | 4 | `sampleSeq` | uint32. 샘플마다 1 증가. 중복 제거용 |
| 8 | 8 | `eventTimeUs` | int64. `MotionEvent`의 실제 이벤트 시각(historical 포함), 탭 단조 시계 |
| 16 | 4 | `x` | float32. 영상 영역(펜 타블렛 모드는 입력 영역) 기준 0~1 |
| 20 | 4 | `y` | float32. 같은 기준 |
| 24 | 4 | `pressure` | float32. `getPressure()`를 0~1로 자른 값. 곡선 적용 전 |
| 28 | 4 | `tilt` | float32. `AXIS_TILT` 원본(라디안). 없으면 NaN |
| 32 | 4 | `orientation` | float32. `AXIS_ORIENTATION` 원본(라디안). 없으면 NaN |
| 36 | 1 | `toolType` | `1` 펜, `2` 지우개(`TOOL_TYPE_ERASER`) |
| 37 | 1 | `buttons` | bit0 펜 기본 버튼, bit1 보조 버튼. 실제 보고되는 것만 |
| 38 | 1 | `flags` | bit0 contact(접촉 중), bit1 historical 샘플 |
| 39 | 1 | 예약 | 0 |

v1과 달리 기울기는 원본 값을 보내고 맥 축으로의 변환은 맥에서 한다. 변환 코드를 한 곳에만 두기 위해서다. 필압 곡선도 맥에서 적용한다.

### 4.4 송신 규칙(탭)

- 펜 입력을 받는 View는 `requestUnbufferedDispatch()`를 호출한다.
- `PenSamples`에는 새 샘플과 함께 직전 샘플 최대 3개를 다시 넣어 단발 손실을 보완한다(`count` 최대 4). 한 `MotionEvent`의 historical samples가 이보다 많으면 여러 메시지로 나눈다. 1단계처럼 TCP로만 보낼 때는 다시 넣지 않아도 된다.
- 한 `PenSamples` 안의 샘플은 `sampleSeq` 오름차순(시간 순서)으로 넣는다. 맥은 처리한 번호 이하를 버리므로, 순서가 뒤집히면 앞 샘플이 버려진다.
- 좌표는 여백을 뺀 영상 영역 기준으로 정규화한다. 영역 밖은 0~1로 자른다.
- 획을 긋는 중에는 `configId`를 바꾸지 않는다(설계 문서 9장). 회전 등은 up 이후 적용한다.
- 앱이 백그라운드로 가거나 연결이 끊기면, 가능한 경우 `InputReset`을 먼저 보낸다.

### 4.5 처리 규칙(맥)

- `sessionId`가 다른 메시지는 버린다.
- `configId`가 현재 값과 다른 `PenSamples`는 버린다. `PenState`의 up·cancel·proximity out은 `configId`가 달라도 **해제 동작으로는 적용**한다(좌표는 쓰지 않음). 눌린 상태가 남지 않게 하기 위해서다.

**위치 샘플(`PenSamples`)**
- `sampleSeq`가 이미 처리한 위치 샘플 번호 이하면 버린다.
- `strokeId`가 이미 끝난(up·cancel) 획 번호 이하면 contact 샘플을 버린다. up 이후의 늦은 이동이 새 획을 만들지 않게 하기 위해서다.
- contact 샘플이 down보다 먼저 오면 최대 8ms 기다린다(조정 가능한 실험값). 그래도 down이 없으면 그 샘플로 획을 시작하고, 나중에 온 같은 `strokeId`의 down은 중복으로 무시한다.

**상태 이벤트(`PenState`)**
- 중복·순서는 `stateSeq`로만 판단한다. `stateSeq`가 이미 처리한 값 이하면 버린다. 위치 샘플의 `sampleSeq`로는 버리지 않는다.
- up·cancel은 해당 `strokeId`가 아직 끝나지 않았으면 항상 적용한다. 이미 끝났으면 무시한다.
- 같은 `strokeId`의 down보다 up·cancel이 먼저 처리되는 경우는 없다. 입력 TCP는 순서를 보장하고, 1단계는 모든 입력을 TCP로 보내기 때문이다. UDP 이동을 켠 뒤에도 상태 이벤트는 TCP로만 보낸다.
- 하트비트가 3초 동안 없거나 `InputReset`을 받으면 눌린 입력을 모두 해제한다. 3초 침묵은 세션을 끝내지 않는다. Wi-Fi 상향 전송이 몇 초 막혀도 연결은 유지된다.
- proximity는 `PenState`의 proximity in/out으로만 바꾼다. v1처럼 down·up에 묶지 않는다.

### 4.6 손가락 입력

제스처는 탭이 인식하고, 맥은 결과만 마우스·스크롤·확대·Dock 스와이프 이벤트로 만든다. 손가락 좌표는 펜과 같은 영상 영역 기준 정규화 좌표다. v1 34바이트 형식은 쓰지 않는다.

`Touch` 본문(헤더 뒤 28바이트, 전체 40바이트):

| 오프셋 | 크기 | 필드 | 설명 |
| ---: | ---: | --- | --- |
| 12 | 1 | `action` | `1` 왼쪽 누름, `2` 왼쪽 끌기, `3` 왼쪽 뗌, `4` 오른쪽 클릭, `5` 스크롤, `6` cancel, `7` 핀치 확대, `8` 여러 손가락 스와이프 |
| 13 | 1 | `clicks` | 스와이프(`8`)에서 축: `1` 가로, `2` 세로. 나머지는 0. 클릭 횟수는 맥이 센다 |
| 14 | 1 | `phase` | 스크롤·핀치·스와이프에서 `1` 시작, `2` 변화, `3` 끝. 스크롤에서만 `4` 손가락 닿음(관성 멈춤) |
| 15 | 1 | 예약 | 0 |
| 16 | 8 | `eventTimeUs` | 탭 단조 시계 µs |
| 24 | 4 | `x` | float32, 0~1 |
| 28 | 4 | `y` | float32, 0~1 |
| 32 | 4 | `dx` | float32. 스크롤·스와이프 이동량(영상 영역 너비 대비 비율), 핀치 배율 변화량. 끝(`3`)에서는 뗄 때 속도(초당 비율) |
| 36 | 4 | `dy` | float32. 영상 영역 높이 대비 비율. 끝에서는 초당 비율 |

탭의 인식 규칙:

- 한 손가락 탭: 누른 자리에서 왼쪽 누름 + 뗌.
- 한 손가락이 터치 slop을 넘어 움직이면 스크롤(터치 화면처럼 내용이 손가락을 따라감). 시작·변화·끝과 뗄 때 속도는 두 손가락 스크롤과 같다. 첫 손가락이 닿고 0.15초 안에 둘째 손가락이 오면 그 스크롤을 속도 0으로 끝내고 두 손가락 제스처로 넘어간다(핀치를 한 손가락씩 시작한 경우). 그 뒤에 온 손가락은 무시한다.
- 0.5초 동안 slop 안에 머물면 길게 누름(탭 화면에 링과 햅틱). 그다음 slop을 넘어 움직이면 누른 자리에서 왼쪽 누름, 이후 끌기, 손을 떼면 뗌. 움직이지 않고 떼면 오른쪽 클릭.
- 손가락이 처음 닿으면(`ACTION_DOWN`) 스크롤 `phase 4`를 보내 맥의 관성 스크롤을 멈춘다.
- 두 손가락: 중심 이동이나 간격 변화가 터치 slop의 2배를 넘는 순간 한 번만 정한다. 간격 변화가 중심 이동보다 크면 핀치, 아니면 스크롤이다. 한 번 정하면 손가락을 뗄 때까지 바꾸지 않는다(스크롤 중 확대, 확대 중 스크롤 간섭 방지).
  - 스크롤: 중심 이동을 시작·변화·끝으로 보낸다. 끝에는 최근 60ms의 이동으로 잰 속도를 담는다. 떼기 전 50ms 넘게 멈춰 있었으면 속도는 0이다.
  - 핀치: `dx = 간격/직전 간격 - 1`(시작은 처음 간격 기준)을 시작·변화·끝으로 보낸다. 끝의 값은 0.
  - 0.3초 안에 움직이지 않고 뗀 두 손가락 탭은 오른쪽 클릭.
- 세 손가락 이상: 진행 중인 스크롤·핀치를 끝내고, 중심이 터치 slop의 3배를 넘게 움직이면 큰 쪽 축으로 정해 스와이프를 시작한다. 이동량은 그 축의 영상 영역 대비 비율이고, 끝에는 초당 비율 속도를 담는다. 손가락 수가 바뀌어도 중심이 튀지 않게 기준점을 다시 잡는다.
- 펜이 닿아 있거나 최근 0.5초 안에 호버 이벤트가 있으면 손가락을 무시하고, 진행 중인 손가락 제스처는 cancel(스크롤이면 스크롤 끝)로 끝낸다. 호버 이탈이 오지 않은 근접 상태는 0.5초 뒤 만료한다.
- 구성 전환(`configure`) 전에는 진행 중 제스처를 cancel하고 입력을 멈춘다.

맥의 처리 규칙:

- 현재 `sessionId`·`configId`가 아닌 `Touch`는 버린다. 다만 뗌·cancel·스크롤 끝이면 눌린 손가락을 해제한다.
- 펜이 닿아 있거나 다른 손가락 제스처가 진행 중이면 새 누름을 무시한다.
- 스크롤은 커서를 스크롤 위치로 옮긴 뒤 연속(픽셀) 스크롤 이벤트로 보낸다. 이동량은 `dx·영상 영역 → 대상 디스플레이 포인트`로 바꾸고 1.25배 한다(관성 포함). `phase 4`는 진행 중인 관성만 멈추고 이벤트를 만들지 않는다.
- 스크롤 끝의 속도가 초당 150pt 이상이면 트랙패드처럼 관성(momentum phase 시작·계속·끝) 스크롤을 1/120초 간격으로 이어 보낸다. 한 단계마다 0.9711배로 줄고, 한 단계 0.5pt 미만이거나 3초가 되면 끝낸다. 다른 손가락 입력이 오면 즉시 끝낸다.
- 핀치는 트랙패드 확대 제스처 이벤트(CGEvent type 29, 시작·변화·끝)로, 스와이프는 Dock 스와이프 이벤트(type 30)로 보낸다. macOS 27의 Dock은 이 이벤트의 CGEvent 필드가 아니라 이벤트에 붙은 IOHIDEvent(DockSwipe: Motion, Progress, Flavor 3, 시작 때 방향 Mask, 끝에 Velocity 자식)를 읽고, 실제 timestamp가 없으면 무시한다. 가로는 Spaces 전환, 세로는 Mission Control·앱 Exposé다. 스와이프 진행도는 `dx × 1.5`(세로는 부호 반전)를 누적하고, 끝에서 속도를 넘겨 macOS가 넘길지 되돌릴지 정한다. 이 배치는 공개 API가 아니며 macOS 27 트랙패드에서 기록한 값이다. 진행도는 손가락이 오른쪽·위로 갈 때 양수다(가로는 태블릿에서 써 보고 맞춤).
- 클릭 횟수(더블클릭)는 펜·손가락 모두 맥이 센다. 직전 누름에서 0.5초·8pt 안이면 1을 더한다.
- `InputReset`, 하트비트 끊김, 세션 종료 때 눌린 손가락, 스크롤, 관성, 핀치, 스와이프를 끝낸다.

## 5. 시계 오프셋 측정

측정 전용이다. 영상 수신 마감과 입력 처리에는 쓰지 않는다.

- 탭이 맥의 입력 UDP 포트로 `TimePing`을 보내고, 맥은 받은 주소로 `TimePong`을 돌려준다.
- 연결 직후 10회, 이후 1초에 1회 보낸다.
- 탭은 `RTT = (t4 − t1) − (t3 − t2)`가 가장 작은 최근 샘플로 `오프셋 = ((t2 − t1) + (t3 − t4)) / 2`를 정한다. 불확실성은 `RTT / 2`로 함께 기록한다.

## 6. 제어 메시지 v2

TCP 9000, UTF-8 JSON 한 줄(`\n`으로 끝남)이 메시지 하나다. 모든 메시지에 `type`이 있다. 모르는 필드는 무시하고, 모르는 `type`은 `error`로 응답한다.

### 6.1 연결 순서

```text
영상 모드:      탭 hello → 맥 session → 탭 ready → 맥 active → 맥이 IDR 송신 → 탭이 첫 프레임 표시 후 입력 재개
펜 타블렛:      탭 hello → 맥 session(video 없음) → 탭 ready → 맥 active → 탭 입력 재개
구성·모드 변경: 맥 configure → 탭 ready(새 configId, lastStateSeq) → 맥 active → (영상 모드면 IDR 송신) → 탭 입력 재개
```

모드는 맥 메뉴 막대에서 고르므로 맥이 `session`으로 정한다.

**전환 확인 절차.** 제어 TCP와 입력 TCP는 서로 다른 연결이라 둘 사이의 도착 순서가 보장되지 않는다. 그래서 `ready`보다 새 구성의 down이 먼저 도착하거나, 이전 획의 up보다 `ready`가 먼저 도착할 수 있다. 이를 막기 위해 최초 세션과 모든 구성 변경에 다음 절차를 쓴다. 연결·구성 변경 때만 왕복이 생기므로 평상시 입력 지연은 늘지 않는다.

1. 탭은 진행 중인 획을 끝낸 뒤(6.3) 새 입력 전송을 멈춘다. 호버 샘플도 보내지 않는다.
2. 탭은 `ready`에 `lastStateSeq`(마지막으로 보낸 `PenState`의 `stateSeq`, 보낸 적이 없으면 0)를 담아 보낸다.
3. 맥은 입력 TCP에서 `lastStateSeq`까지의 `PenState`를 모두 처리한 뒤 새 구성을 적용하고 `active`를 보낸다.
   - 1초 안에 `lastStateSeq`까지 도착하지 않으면 눌린 입력을 모두 해제하고(`InputReset`과 같은 처리) 새 구성을 적용한다. 이때 `active`에 `"inputReset":true`를 넣는다.
4. 탭은 `active`를 받은 뒤 입력을 재개한다. 영상 모드에서는 새 구성의 첫 프레임을 표시할 때까지 더 기다린다. 사용자가 보지 못한 화면에 입력하지 않게 하기 위해서다(설계 문서 10장의 "첫 키프레임 수신 후 입력 활성화").
   - `inputReset`이 `true`면 탭은 자신의 펜 상태도 떼어진 것으로 보고, 다음 입력은 새 획(proximity in부터)으로 시작한다.

`active` 이후에 도착한 이전 구성의 메시지는 4.5 규칙대로 처리한다. 위치 샘플은 버리고, 해제 이벤트는 해제 동작으로만 적용한다.

### 6.2 `hello` (탭 → 맥)

```json
{"type":"hello","proto":2,"device":"SM-X916B","app":"0.1.0",
 "panel":{"width":2960,"height":1848,"refreshRates":[60,120],"currentRefresh":120},
 "decoders":[{"codec":"h264","maxLevel":"5.2","lowLatency":true},
             {"codec":"hevc","maxLevel":"5.2","lowLatency":true}],
 "input":{"stylus":true,"pressure":true,"tilt":true,"hover":true,"buttons":1},
 "videoPort":50123}
```

- `decoders`는 `MediaCodecInfo` 조회 결과다. `lowLatency`는 `FEATURE_LowLatency` 지원 여부다.
- `videoPort`는 탭이 미리 연 영상 수신 UDP 포트다.
- 값은 예시이며 실제 기기에서 조회한 값을 넣는다.

### 6.3 `session`·`configure` (맥 → 탭), `ready` (탭 → 맥)

```json
{"type":"session","sessionId":17,"mode":"extend",
 "inputPorts":{"tcp":50200,"udp":50201},
 "config":{"configId":1,"codec":"h264","profile":"high","level":"5.2",
           "width":1920,"height":1200,"fps":120,"bitrate":20000000,
           "color":{"primaries":"bt709","transfer":"bt709","matrix":"bt709","range":"limited"},
           "rotation":0,
           "content":{"x":0,"y":0,"width":1920,"height":1199},
           "target":{"widthPt":1480,"heightPt":924}}}
```

펜 타블렛 모드의 `session` 예:

```json
{"type":"session","sessionId":18,"mode":"tablet",
 "inputPorts":{"tcp":50200,"udp":50201},
 "config":{"configId":1,
           "target":{"widthPt":1512,"heightPt":982,"rotation":0},
           "area":{"x":0.0,"y":0.0,"width":1.0,"height":1.0},
           "mapping":"absolute"}}
```

**필드**
- `mode`: `extend` | `mirror` | `tablet`. `tablet`이면 `config`에 영상 필드(`codec`~`content`)를 넣지 않는다.
- `width`·`height`는 인코딩한 영상의 표시 크기다. 코덱 정렬로 coded size가 다르면 크롭 정보는 비트스트림의 SPS로 전달한다.
- `content`: 영상 안에서 실제 화면이 차지하는 사각형(영상 픽셀 좌표). 원본 비율을 지키느라 영상 안에 여백이 생기면 그 여백을 뺀 영역이다. 여백이 없으면 영상 전체다. 탭은 영상을 패널에 맞춘 뒤, 패널 위에서 이 사각형이 놓인 위치를 계산한다.
- `target`: 입력이 들어갈 맥 화면의 논리 크기(포인트)와 회전. 영상 모드에서는 탭이 종횡비 확인에만 쓰고, 맥 화면 좌표로의 변환은 맥이 한다.
- `area`(tablet 전용): `target` 안에서 펜 입력을 매핑할 사각형. `target` 기준 0~1 값이다. 기본은 화면 전체다.
- `mapping`(tablet 전용): 1단계는 `absolute`만 정의한다. 상대 이동은 이후에 추가한다.

**정규화 좌표의 기준(4.3의 `x`·`y`)**
- 영상 모드: 패널 위에 표시된 `content` 사각형. 왼쪽 위가 (0,0), 오른쪽 아래가 (1,1)이다.
- 펜 타블렛 모드: 탭의 입력 사각형. 탭은 `area` 크기 × `target` 크기로 종횡비(`area.width·widthPt : area.height·heightPt`)를 구하고, 이 비율을 지킨 가장 큰 사각형을 패널 가운데에 둔다. 그 사각형의 왼쪽 위가 (0,0)이다.
- 두 경우 모두 `rotation`은 맥 화면의 회전이다(0·90·180·270). 탭 자신의 회전 처리는 탭 안에서 끝내고, 보내는 좌표는 맥 화면 방향 기준으로 맞춘다.

**`configure`(실행 중 구성·모드 변경)**
- 형식은 `session`에서 `inputPorts`를 뺀 것과 같다. `sessionId`, `mode`, `config`를 모두 담는다. 모드 변경(`tablet` ↔ `extend` 등)도 `configure`로 하며, 세션은 유지한다.
- 새 세션(`sessionId` 변경)은 재연결 때만 만든다.
- 맥은 펜 획이 진행 중이면(down 이후 up·cancel 전) `configure`를 보내지 않고 획이 끝날 때까지 기다린다. 탭도 획 도중에 `configure`를 받으면 획이 끝난 뒤 적용하고 `ready`를 보낸다.
- 맥은 `active`를 보내기 전까지(6.1 전환 확인 절차) 이전 구성을 유지한다.
  - 영상 없음 → 영상 모드: `active` 뒤 새 `configId`의 IDR부터 보낸다.
  - 영상 모드 → 영상 없음: `active`를 보내면서 영상 송신을 멈춘다. 탭은 `ready`를 보낼 때 디코더를 해제한다.
  - 영상 모드 → 다른 영상 구성: `active` 전까지는 이전 구성의 영상을 계속 보낼 수 있고, `active` 뒤 새 구성의 IDR부터 보낸다.

**`ready`** (탭 → 맥)
- `{"type":"ready","configId":1,"lastStateSeq":0}`. 탭이 해당 구성을 적용했고 입력 전송을 멈췄다는 뜻이다. 영상 모드는 디코더 준비 완료, 펜 타블렛 모드는 입력 사각형 준비 완료다.

**`active`** (맥 → 탭)
- `{"type":"active","configId":1,"inputReset":false}`. 맥이 `lastStateSeq`까지 처리하고 해당 구성을 적용했다는 뜻이다. 탭은 이것을 받은 뒤에만 입력을 재개한다.

### 6.4 실행 중 메시지

| `type` | 방향 | 내용 |
| --- | --- | --- |
| `keyframeRequest` | 탭 → 맥 | `configId`, `lastGoodFrameId`, `reason`. 맥은 여러 요청을 합치고 최소 200ms 간격으로 응답(초기값) |
| `stats` | 탭 → 맥 | 1초마다. 수신·디코딩·표시 fps, 손실 패킷 수(`packetSeq` 기준), 마감 초과 프레임 수, 디코더 대기열, 실제 패널 주사율, 열 상태, Wi-Fi 저지연 잠금 적용 여부. 직전 1초에 조립된 프레임의 `arrivalP50Us`·`arrivalP95Us`·`arrivalMaxUs`(맥 캡처→탭 조립 완료, 시계 오프셋 적용, 오프셋이 없으면 생략)와 `decodeP50Us`·`decodeP95Us`(디코더 입력→출력). 맥의 적응 제어가 이 값을 쓴다 |
| `orientation` | 탭 → 맥 | `{"type":"orientation","portrait":bool}`. 탭 화면 방향이 바뀌면 보낸다. 맥은 가상 모니터의 가로·세로를 바꾸고 새 `configure`(가로·세로가 바뀐 전송 크기)로 이어 간다. 펜 획 중에는 획이 끝난 뒤 적용된다 |
| `heartbeat` | 양방향 | 1초마다 `{"type":"heartbeat","t":<보낸 쪽 단조 µs>}`. 맥은 3초 동안 아무 줄도 받지 못하면 눌린 입력만 해제하고, 10초가 되면 `bye`(`reason: "timeout"`)를 보내고 끊는다. 탭은 10초 동안 받지 못하면 끊고 다시 연결한다 |
| `bye` | 양방향 | `reason`. 명시적 종료. 맥은 가상 모니터를 제거. 맥이 보낸 `reason: "reconnect"`(설정·모드 변경)와 `"timeout"`(탭 신호 끊김)이면 탭은 오류로 표시하지 않고 즉시 다시 연결. 그 밖의 사유: `"disconnected on the Mac"`(맥에서 연결 끊기), `"shutdown"`(맥 앱 종료), `"replaced"`(새 연결이 대신함), `"closed"`(그 밖의 종료) |
| `error` | 양방향 | `code`, `message`. `proto_mismatch`, `unsupported_config`, `unknown_type` 등 |

### 6.5 페어링과 TLS

제어 채널은 TLS 1.3이다. 맥과 탭은 각자 자체 서명 인증서를 가진다(맥: `~/Library/Application Support/MacTab/identity.pem`, 탭: Android keystore 안의 EC P-256 키). TLS는 상대 인증서를 검증하지 않고, 대신 인증서 SHA-256 지문을 페어링으로 신뢰한다. 맥은 클라이언트 인증서를 요구하므로 탭의 지문도 핸드셰이크에서 확인된다.

1. 탭은 연결마다 32바이트 난수 `tabNonce`를 만들고 `hello`에 `pairCommit = SHA-256("MacTab pair commit v1" ‖ tabNonce)`를 넣는다. 맥 지문을 신뢰 목록에 갖고 있지 않으면 `pairRequest: true`도 넣는다.
2. 맥이 탭 지문을 신뢰하고 `pairRequest`가 없으면 묻지 않고 `session`으로 진행한다.
3. 아니면 맥이 `{"type":"pair","nonce":macNonce}`를 보내고, 탭은 `{"type":"pairReveal","nonce":tabNonce}`로 답한다. 맥은 commit과 다르면 `pair_failed`로 끊는다.
4. 양쪽이 `코드 = SHA-256("MacTab pair code v1" ‖ 맥 지문 32B ‖ 탭 지문 32B ‖ macNonce ‖ tabNonce)` 앞 4바이트(big-endian) mod 1,000,000을 6자리로 화면에 띄운다.
5. 사용자가 두 화면의 코드가 같은지 보고 맥과 탭에서 각각 승인한다. 탭은 `{"type":"pairConfirm","accept":bool}`을 보낸다. 둘 다 승인하면 맥은 탭 지문을 저장하고 `{"type":"paired"}`를 보낸 뒤 `session`으로 진행하며, 탭은 맥 지문을 저장한다. 한쪽이라도 거부하면 `not_approved`.
6. 탭은 맥 지문을 신뢰하지 않았고 이번 연결에서 `paired`도 받지 않았다면 `session`을 거부한다(가짜 맥에 펜 입력을 보내지 않는다).

탭이 맥의 nonce를 보기 전에 자기 nonce를 commit하므로, 양쪽과 각각 TLS를 맺는 중간자는 두 화면의 코드를 일치시킬 값을 고를 수 없다(우연히 맞을 확률 100만분의 1).

남은 것: 영상 UDP는 평문이다. 같은 망에서 패킷을 볼 수 있는 사람은 화면을 볼 수 있다. 입력은 token으로 끼워 넣기를 막지만, 입력 TCP 자체는 암호화하지 않는다.

## 7. 이번 초안에서 보류한 것

- **페어링·암호화(사용자 결정, 2026-11-11):** 설계 문서 10장의 QR 페어링과 TLS는 **펜 타블렛 모드(설계 문서 12장 1단계)와 Wi-Fi 기준 화면 전송(3단계)을 검증한 뒤에 추가**한다. 그 전까지는 신뢰하는 로컬 네트워크를 전제로 평문을 쓴다.
  - (2026-11-11 갱신) 제어 TLS와 코드 페어링, 입력 token을 6.5·4.1로 추가했다. QR은 새 의존성이 필요해 보류했다. 영상 UDP 암호화는 아래 방향대로 남아 있다.
  - 평문 기간에도 맥은 `hello`를 받은 뒤 메뉴 막대에서 연결을 승인해야 세션을 시작한다. 승인 전에는 입력을 주입하지 않는다.
  - 추가할 때는 제어 TCP를 TLS로 감싸고, UDP 영상·입력에는 제어 채널에서 교환한 세션 키로 인증·암호화를 붙이는 방향을 검토한다. 헤더 형식 변경이 필요하면 `version`을 올린다.
  - 평문 상태는 개인 사용·검증용이며, 다른 사람이 쓰는 네트워크(공용 Wi-Fi 등)에서의 사용을 전제로 하지 않는다.
- **FEC·재전송:** 헤더 `flags`의 예약 비트로 확장 여지만 남겼다.
- **전송 교체(WebRTC·QUIC):** 설계 문서 10장대로 측정 후 결정한다. 교체하더라도 3·4장의 프레임·입력 의미는 유지한다.
- **USB 영상:** 설계 문서 8장대로 선택 단계다.

## 8. 검토 기록과 남은 질문

### 8.1 1차 검토 반영(Codex, 2026-11-11)

| 지적·질문 | 결정 | 반영 위치 |
| --- | --- | --- |
| UDP 위치 샘플이 먼저 오면 TCP up이 중복 제거에 걸림 | `PenState`에 별도 `stateSeq`. up·cancel은 위치 샘플 번호로 버리지 않음 | 4.2, 4.5 |
| 영상 헤더에 `sessionId` 없음 | 헤더 36바이트로 확장, 조립 키 `sessionId + configId + frameId` | 3.2, 3.4 |
| 조립 이후의 디코딩 순서·통째 누락 미정의 | 인코딩 순서 공급, 누락 판정 2가지, 종류를 모르면 참조로 간주해 IDR 요청 | 3.4 |
| 펜 타블렛 모드의 좌표 설정 부족 | `target`·`area`·`mapping` 추가, 영상 모드에 `content` 추가, 정규화 기준 명시 | 6.3 |
| 실행 중 모드 변경 방법 없음 | `configure`에 `mode` 포함, 세션 유지. 획 도중에는 변경하지 않음 | 6.1, 6.3 |
| `lastSendOffset` 64µs 단위 | 헤더 확장에 맞춰 uint32 µs로 통일 | 3.2 |
| down 대기 8ms | 조정 가능한 실험값으로 유지. 1단계는 모든 입력을 TCP로 보냄 | 4.1, 4.5 |
| v1 손가락 입력 형식 | 쓰지 않음. v2 `Touch`로 대체(탭이 제스처 인식) | 4.6 |

### 8.2 2차 검토 반영(Codex, 2026-11-11)

| 지적·질문 | 결정 | 반영 위치 |
| --- | --- | --- |
| 제어 TCP와 입력 TCP 사이의 도착 순서가 보장되지 않아 구성 전환 때 입력이 섞임 | `ready`에 `lastStateSeq`, 맥의 `active` 확인 뒤 입력 재개. 최초 세션에도 적용 | 6.1, 6.3 |
| Android 최소 지원 API | Android 13(`minSdk 33`). API별 시각 변환 표 | 2장 |
| 영상 여백 처리 위치 | 맥 인코딩 구현에서 정하고 `content`로 전달(합의) | 6.3 |

### 8.3 남은 질문

없음. 다음 단계는 공통 테스트 벡터 작성(맥 쪽 먼저)과 1단계(펜 타블렛 모드) 구현이다.

## 9. 담당 경계

| 담당 | 이 문서에서 구현할 부분 |
| --- | --- |
| 맥(Claude Code) | 3.3 송신, 4.5 입력 처리, 5장 `TimePong`, 6장의 `session`·`configure`·`active`·`keyframeRequest` 처리·`heartbeat`, mDNS TXT `proto=2` |
| Android(Codex) | 3.4 수신, 4.4 입력 송신, 5장 `TimePing`과 오프셋 계산, 6장의 `hello`·`ready`(입력 일시 정지·`lastStateSeq`)·`stats`·`heartbeat`, mDNS 검색 |

규약 바이트 형식은 양쪽이 같은 테스트 벡터(헤더·샘플의 예시 바이트열)로 확인한다. 테스트 벡터는 이 초안이 확정된 뒤 맥 쪽에서 먼저 만들어 공유한다.
