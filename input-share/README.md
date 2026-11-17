# MacTab 입력 공유

**Mac ↔ Windows 독립 버전:** [설계·실행·빌드 안내](DESKTOP.md). 아래 내용은 Galaxy Tab 입력 공유 모듈의 기존 안내입니다.

Galaxy Tab의 Android 화면을 그대로 쓰면서 Mac 키보드·마우스·트랙패드를 넘기는 독립 모듈입니다. 영상 전송이나 가상 디스플레이를 사용하지 않습니다. 기존 `client/`, `server/`, 빌드 설정, 프로토콜 파일에는 의존하거나 수정하지 않습니다.

## 실행

필요한 기존 도구: macOS 14 이상, Swift Command Line Tools, JDK 11 이상, Android SDK의 `platform-tools/adb`, `build-tools/35.0.0`, `platforms/android-35`. 빌드 스크립트는 도구나 패키지를 설치하지 않습니다.

```sh
cd /Users/dlgksdnf/Desktop/MacTab/input-share
/usr/bin/python3 -I scripts/build.py --test
open '.build/MacTab Input Share.app'
```

- Galaxy Tab은 Mac과 이미 페어링된 무선 디버깅 연결이 필요합니다. USB ADB도 같은 경로로 동작합니다. 신규 ADB 페어링 UI는 아직 포함하지 않습니다.
- 앱에서 Galaxy Tab을 고르고 **연결**합니다. Mac 입력 수집에는 **손쉬운 사용** 권한이 필요합니다. 별도 앱의 권한이며 기존 MacTab 권한이나 설정을 수정하지 않습니다.
- 기본 위치는 Mac 오른쪽입니다. 연결된 변의 가운데 부분에서 커서를 조금 더 밀면 입력을 받는 화면의 반투명 띠가 포인터에 눌려 휘어지며 넘어갑니다. 단순히 끝에 닿은 한 번의 움직임만으로는 전환하지 않습니다. 갤탭에서 같은 변으로 돌아오면 Mac으로 복귀합니다.
- 배치 화면에서 갤탭을 드래그해 상하좌우 및 변을 따라 어긋난 위치를 지정합니다. 방향 버튼으로 중앙 정렬할 수도 있습니다. Mac 화면이 여러 개면 기준 화면을 클릭합니다. 다른 Mac 화면과 겹치는 배치는 전환하지 않습니다.
- 갤탭 조작 중에는 Mac 커서를 숨겨 화면 가운데에 고정하고 투명한 입력 창이 Mac 앱으로의 입력을 막습니다. 조작 중인 기기는 메뉴 막대 아이콘으로 표시합니다. 말풍선·파동 효과는 사용하지 않습니다. 복귀하면 이전 Mac 앱과 경계의 커서 위치를 복원합니다.
- **Control + Option + Escape**는 긴급 Mac 복귀입니다. 메뉴 막대의 키보드 아이콘에서도 복귀·중지·종료할 수 있습니다.
- 버튼을 누른 드래그나 일반 키를 누른 상태에서는 화면을 넘기지 않습니다. 다른 운영체제로 파일을 끌어 옮기는 기능은 포함하지 않습니다.

## 현재 입력 범위

| 입력 | 동작 |
| --- | --- |
| 마우스 이동·클릭·드래그 | Android UHID 마우스, 실제 시스템 커서 |
| 좌우·가운데·추가 버튼 | 최대 5개 HID 버튼; 앱별 동작은 Android가 결정 |
| 트랙패드·마우스 스크롤 | 가로/세로 스크롤, 속도·방향 조절 |
| 키보드 | 물리 키 코드, 조합 키, Android 자체 반복 및 IME 조합 |
| Command 편집 키 | 기본적으로 Control로 전달; Command-Tab은 Alt-Tab |
| Caps Lock 한영 전환 | HID LANG1로 전달; Android 키보드/IME 지원 필요 |
| 복귀 판단 | Samsung의 실제 논리 커서 좌표; 전송한 이동량을 더해 추정하지 않음 |

한글은 Mac에서 문자열로 조합해 붙여넣는 방식이 아닙니다. 갤탭의 물리 키보드 언어·IME가 입력을 처리합니다. 앱별 단축키, 시스템 예약 키, 세 손가락 제스처, 클립보드·파일 공유는 별도 범위입니다.

## Android 지원과 권한

현재 백엔드는 Samsung의 `IInputManager.getCursorPositionInLogicalDisplay(0)`에 의존합니다. 실기기 확인 대상은 **SM-X910 / Android 16(API 36)**입니다. 일반 Android나 다른 One UI 버전 지원을 보장하지 않습니다. 필요한 API가 없으면 제어를 시작하지 않습니다.

사용자가 승인한 ADB shell 권한으로 작은 Java 보조 프로세스를 실행하고 `/dev/uhid`에 가상 키보드·마우스를 만듭니다. APK·접근성 서비스를 설치하거나 루팅하지 않습니다. 화면 회전, 포인터 속도, 키보드 언어 등 Android 전역 설정도 변경하지 않습니다. Android 키보드 설정이 필요할 경우 사용자가 직접 선택해야 합니다.

보조 파일은 세션마다 고유한 `/data/local/tmp/mactab-inputshare-<UUID>.jar`에 복사됩니다. 연결은 localhost의 임의 ADB forward 포트와 세션별 256비트 토큰을 사용합니다. 앱은 자신이 만든 프로세스·forward·임시 파일·시각 효과 레이어만 정리합니다. 공용 ADB 서버(5037)를 재시작하거나 기존 MacTab 연결을 정리하지 않습니다. 대신 전용 ADB 서버(포트 5047, `MACTAB_ADB_SERVER_PORT`로 변경)를 쓰고 앱을 끌 때 그 서버만 끕니다. 네트워크를 바꾼 뒤 공용 서버가 네트워크를 잃어 "No route to host"만 내던 경우가 있었기 때문입니다. 전용 서버에 갤탭이 없으면 Bonjour로 페어링된 무선 디버깅 서비스(`_adb-tls-connect._tcp`)를 찾아 직접 `adb connect`하고, Galaxy Tab이 아닌 기기는 다시 끊습니다(15초에 한 번). 무선 구간의 인증·암호화는 페어링된 무선 ADB가 담당합니다.

## 나중에 기존 작업과 합치기

**`input-share/` 폴더 전체가 이동·통합 단위**입니다. 현재 체크아웃의 기존 파일 상태나 미완성 변경을 복사하지 않습니다.

| 경계 | 담당 |
| --- | --- |
| `mac/Sources/InputShareCore` | 화면 배치, 좌표 변환, 제어 소유권, 물리 키 매핑; Swift 라이브러리 |
| `mac/Sources/MacTabInputShare/ShareController.swift` | `start()`, `stop()`, `returnToMac()`, `updateLayout()` 및 상태 콜백; 입력 전환 |
| `mac/Sources/MacTabInputShare/PointerCapture.swift` | 전면 입력 창과 커서 숨김·고정·복원 |
| `mac/Sources/MacTabInputShare/EdgeTransition.swift` | Mac이 입력을 받을 때 나타나는 경계 띠와 원형 포인터 효과 |
| `mac/Sources/MacTabInputShare/ADBTransport.swift` | 보조 프로세스 및 연결 수명 관리 |
| `mac/Sources/MacTabInputShare/App.swift` | 독립 앱과 배치 UI; 기존 앱 UI로 교체 가능한 얇은 진입점 |
| `android/src/com/mactab/inputshare` | APK와 독립된 Android shell 입력 백엔드 및 수신 화면의 SurfaceControl 경계 효과 |

기존 작업 완료 후 가장 작은 통합은 기존 MacTab 메뉴에서 이 앱을 실행하는 것입니다. 기존 Go/Android 빌드에 새 의존성을 넣지 않아도 됩니다. 단일 앱에 소스 통합하려면 `ShareController`와 UI 어댑터를 새 Swift 타깃으로 연결하고, 기존 메뉴의 연결·중지 동작을 위 수명주기 메서드에 연결합니다. 기존 화면 스트리밍/펜 프로토콜과 입력 공유 프로토콜은 분리된 채 유지합니다. 제품에서 모드 선택 UI를 합칠 때만 기존 디스플레이 모드와 입력 공유 중 어느 쪽을 활성화할지 상위에서 결정하면 됩니다.

독립 번들 ID는 `com.androidmac.mactab.inputshare`, 설정 도메인은 `com.androidmac.mactab.inputshare.settings`입니다. 빌드 결과는 이 폴더의 `.build/` 아래에만 생성됩니다. 기존 인증서를 쓸 수 있으면 `MacTab Local`, 없으면 ad-hoc 서명하며, `MACTAB_SIGN` 환경 변수로 변경할 수 있습니다. `ADB`, `INPUT_SHARE_HELPER`로 실행 파일 경로를 지정할 수 있습니다.

## 통신과 복구 계약

UTF-8 JSON 한 줄이 메시지 하나이며 버전은 `1`입니다. 최대 요청 길이는 4096자입니다. `hello(protocol, token)` 인증 후 `enter(epoch, x, y)` → `entered`를 받아야 입력을 전송합니다. 좌표 단위는 Android 논리 픽셀입니다.

- `pointer(epoch, seq, dx, dy, buttons)`: 상대 HID 이동량, 부호 있는 16비트 축, 5비트 버튼.
- `keyboard(epoch, seq, report)`: modifier/reserved/6 key usage의 8바이트 HID 보고서.
- `scroll(epoch, seq, x, y)`: 가로/세로 휠 단위, 실수 허용.
- `transition(phase, edge, position, progress)`: `edgeOverlay` 기능이 있는 수신 측에 표시하는 비입력 시각 효과. 180ms 동안 갱신이 없으면 숨기며, 입력 소유권을 바꾸지 않습니다.
- `leave(epoch)`: 키·버튼을 모두 해제하고 Mac으로 복귀.
- `ping(id)` / `pong(id)`: 연결 생존 확인. 원격 조작 중 100ms, 로컬 중 500ms 간격.
- `state`: 실제 커서 좌표, 크기, 회전, 잠금, epoch, 마지막 seq. 원격 중 약 8ms 간격, 로컬 중 1초 간격.
- `ack: true`는 진단용 Android 입력 제출 확인 응답을 켭니다. 화면 렌더 완료 응답은 아닙니다.

`epoch`가 지난 진입 요청, 중복·역순 `seq`, 비활성 세션 입력은 적용하지 않습니다. Android는 350ms 동안 메시지가 없으면 키·버튼을 해제합니다. Mac은 진입 응답 250ms, 원격 응답 350ms 지연 시 포인터를 복구합니다. 잠금·화면 회전·잠자기·연결 오류에도 해제합니다. 재연결 시 ADB 주소가 바뀌었으면 실제 기기 시리얼을 대조하며 같은 모델이라는 이유만으로 다른 기기에 연결하지 않습니다. 커서 위치 정렬은 진입 시에만 수행하며, 일반 이동에는 Android의 기본 마우스 가속을 그대로 사용합니다.

## 확인 방법과 측정 해석

`scripts/build.py --test`는 추가 프레임워크 설치 없이 8개 Swift 검사를 실행합니다: 네 방향 경계, 부분 접점, 세로 화면/음수 원점, 오래된 응답, 응답 기한, 키 조합/해제, 계속 밀기/접촉 취소, 프로그램의 커서 이동량이 실제 움직임에 섞이는 회귀 사례.

이미 연결된 갤탭에서 다음 검사는 실제 포인터를 움직입니다. 잠금을 풀고 기존 입력 공유를 중지한 뒤 실행합니다. 앱 설치, 클릭, 문자 입력은 수행하지 않으며 마지막에 기존 커서 위치로 복원을 시도합니다.

```sh
/usr/bin/python3 -I scripts/device_check.py --serial '<adb devices -l의 정확한 시리얼>'
```

실기기 검사에서는 네 변 진입, 실제 포인터 이동, 키보드/스크롤 제출, 중복·오래된 패킷 거부, 350ms 입력 해제를 확인합니다. 입력 ACK 왕복 시간과 Android 내부 제출 시간을 분리해 출력합니다. 이 값들은 물리 입력부터 화면 표시까지의 지연이 아닙니다. 영상 인코딩·디코딩은 없지만 무선망·ADB·Android 입력 처리·화면 주사율 지연은 남습니다. 목표 지연이나 기존 무선 모니터 대비 배수 개선을 측정 없이 보장하지 않습니다.

UHID 형식은 scrcpy의 Apache-2.0 소스를 참고해 적용했습니다. 정확한 소스와 라이선스는 `third-party/NOTICE.md`, `third-party/scrcpy-LICENSE`에 있습니다.

전환 UI는 [Apple의 공식 사용 설명](https://support.apple.com/en-us/102459)의 경계를 밀어 통과하는 상호작용을 참고한 자체 Core Animation 구현입니다. Apple의 비공개 코드를 사용하거나 동일한 효과임을 주장하지 않습니다. 수신 측 갤탭에는 세션 전용 SurfaceControl 레이어, Mac으로 돌아올 때에는 비활성 AppKit 패널에 표시합니다. 갤탭의 해당 API가 지원되지 않으면 Mac 쪽 미리보기로 대체합니다. Android 효과는 현재 실기기 연결 복구 후 검증이 필요한 상태입니다. 동작 줄이기 설정을 따릅니다. 커서 제어는 [Apple의 전면 앱 요구사항](https://developer.apple.com/documentation/coregraphics/cgdisplayhidecursor(_:))에 맞춰 입력 창이 활성화된 뒤 실행하며, 실패하면 Android 진입을 취소합니다.


### 전환 오판정 회귀 확인

macOS에서 커서를 화면 중앙으로 옮기면 그 이동량이 이후 물리 마우스 이벤트에 섞여 들어오는 경우가 확인되었습니다. 실제 재현 로그에서는 왼쪽 진입 직후 약 +900픽셀 이동이 발생해 곧바로 복귀했습니다. `WarpMotion`은 이 모듈이 수행한 이동량을 기록하고, 입력을 큐에 합치거나 경계 판정하기 전에 해당 성분을 제거합니다. 이 로그 사례와 복귀 시 반대 방향 이동을 핵심 검사에 포함했습니다. 최신 실기기 왕복 검증은 무선 ADB 재연결 후 진행해야 합니다.

`MacTabInputShare --check-capture`는 Android 연결 없이 전면 입력 확보, 커서 고정, 위치·이전 앱 복원을 확인하는 명시적 개발 검사입니다. 잠금이 풀린 대화형 Mac 세션에서 기존 입력 공유를 중지하고 실행해야 합니다. `--trace <파일>`은 전환 단계와 포인터 좌표만 기록하며 키 코드·입력 문자열·클립보드를 기록하지 않습니다.
