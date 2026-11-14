# Mac ↔ Windows Input Share 0.2.0

독립 Mac 앱과 Windows 에이전트입니다. 기존 MacTab UI polish 앱, Galaxy Tab 앱, 모니터/펜 스트리밍 서버와 별도로 빌드하고 실행합니다.

## 이 책상의 화면 구성

| 화면 사용 방식 | Windows | Mac | 기기 간 커서 경계 |
| --- | --- | --- | --- |
| Windows 듀얼 · Mac 따로 사용 | LG 27GP850 + AW2525HM, Dell 주화면 | 맥북 | 입력 공유 꺼짐 |
| Windows 듀얼 · 맥북과 입력 공유 | LG + Dell, Dell 주화면 | 맥북 | Dell 아래 ↔ 맥북 위 |
| Dell에서 Mac 사용 · 클램쉘 | LG만, 임시 주화면 | Dell | LG 오른쪽 ↔ Dell 왼쪽 |
| Dell에서 Mac 사용 · 맥북 열림 | LG만, 임시 주화면 | Dell + 맥북 | LG ↔ Dell; Mac 화면은 Dell 위 / 맥북 아래 |

Dell AW2525HM의 Windows 입력은 DP, Mac 입력은 HDMI 2입니다. Windows는 실제 디스플레이 경로를 일시적으로 비활성화하며, 커서만 제한하는 방식으로 숨겨진 Windows 화면을 남기지 않습니다. 원래 배치·주화면·모드·주사율은 복귀할 때 복원합니다.

Mac에서 Dell을 사용하지 않을 때는 연결된 외부 화면을 내장 화면의 미러로 구성해 보이지 않는 Mac 작업 공간을 없앱니다. Dell을 사용할 때는 확장 화면으로 바꾸고, 내장 화면이 켜져 있으면 Dell 아래 중앙에 배치합니다. 이 변경은 앱 수명에 한정한 CoreGraphics 구성입니다.

## 처음 실행

1. 이전 Gemini Mac↔Windows Input Share와 Windows 에이전트를 종료합니다. **Claude의 MacTab UI polish와 Galaxy Tab 앱은 업데이트하지 않습니다.**
2. Windows에서 `mactab-input-win.exe`를 실행합니다. 같은 폴더의 `mactab-input-win.exe.manifest`도 함께 보관합니다.
3. Mac에서 **Mac Windows Input Share.app**을 실행하고 Windows PC를 고릅니다. 자동 검색이 안 되면 PC IP 연결을 사용합니다.
4. Mac에 나타나는 기기 코드를 Windows 실행 창의 **Device code**와 비교하고, 같은 창의 **Connection key**를 입력합니다. 연결 키는 채팅이나 로그에 붙여넣을 필요가 없습니다.
5. Mac 앱의 **입력 제어 권한 설정**으로 이 독립 앱에 손쉬운 사용 권한을 허용합니다.
6. 화면 사용 방식을 고르고 **구성 적용**을 누릅니다. 첫 실기기 확인에서는 입력 자동 전환을 끈 상태로 모니터의 DP / HDMI 2를 직접 선택할 수 있습니다.

Windows 방화벽에서 실행 허용이 필요한 경우 같은 사설 네트워크에서 연결할 수 있도록 설정합니다. TCP 49200은 인증된 입력 연결, UDP 49201과 Bonjour는 기기 검색에 사용합니다.

## 조작과 복구

- 양쪽 컴퓨터에 연결된 키보드·마우스 모두 상대를 제어할 수 있습니다. 화면 경계를 밀어 통과하면 출발 커서를 숨기고 도착 OS의 시스템 커서를 조작합니다.
- Mac 메뉴 막대의 키보드 아이콘에서 설정 열기, 입력 복귀, Windows 듀얼 화면 복귀, 종료를 사용할 수 있습니다.
- **Control + Option + Escape / Ctrl + Alt + Escape:** 입력을 로컬로 복구합니다.
- **Windows 키보드 Ctrl + Alt + Shift + F12:** Mac에 접속할 수 없어도 Windows 쪽에서 듀얼 화면 복귀를 요청합니다.
- Windows 실행 파일에 `--restore-displays`를 주면 보관된 Windows 화면 구성을 복원합니다. 모니터 입력은 DP로 직접 선택할 수 있습니다.
- Wi-Fi 끊김은 입력 제어를 해제합니다. 이 사실만으로 Dell 화면을 강제로 Windows에 빼앗아 오지는 않습니다.

## 자동 전환 범위

**Dell 입력도 자동 전환**을 켜면 DDC/CI로 DP ↔ HDMI 2를 요청하고 결과를 조회합니다. 확인되지 않으면 성공으로 처리하지 않고 수동 입력 선택을 안내합니다.

**모니터에서 입력을 바꾸면 구성도 따라가기**는 현재 입력 조회가 지원될 때 동작합니다. 한 번 구성을 적용한 기기에 재접속하면 입력 조회 결과에 맞춰 사용 상태를 복구합니다. 조회가 불가능하면 화면 구성을 직접 선택합니다.

일부 모니터/드라이버는 비활성 영상 단자의 DDC/CI 접근을 막습니다. Windows에서 Dell을 분리한 상태에서 OSD 입력 변경을 감지할 수 있는지는 AW2525HM 실기기에서 확인해야 합니다. 이때도 앱의 구성 적용, Windows 복구 단축키, 수동 DP / HDMI 2 선택으로 각 구성을 사용할 수 있습니다.

뚜껑 열림/닫힘과 Mac 화면 연결 변경은 화면 목록을 다시 읽어 배치를 갱신합니다. Mac 영상 연결 종료를 감지하면 Windows 듀얼 화면 복귀를 요청합니다. Mac이 즉시 잠들어 통신할 수 없는 경우 Windows 복구 단축키를 사용합니다.

## 빌드

추가 전역 패키지나 도구를 설치하지 않습니다. 기존 Swift, Go, macOS SDK를 사용합니다. 데스크톱 전용 빌드는 Android SDK를 요구하지 않습니다.

```sh
python3 -I input-share/scripts/build.py --desktop-only --release --test
cd input-share/windows
./build-win.sh
```

Mac 기본 출력은 `input-share/.build/desktop/Mac Windows Input Share.app`입니다. `--output-dir`로 출력 폴더를 바꿀 수 있습니다. Windows는 `MACTAB_DESKTOP_OUT` 환경 변수로 출력 폴더를 지정합니다.

Mac 앱 ID는 `com.androidmac.mactab.desktop-inputshare`이며, 기존 Galaxy Tab 헬퍼의 URL 스킴과 MacTab 상태 파일을 사용하지 않습니다.

## 검사와 실기기 확인

- Windows: 상태 전환, ACK, 전송 정체, 긴급 복귀, 만료/중복 입력, 조회 중 입력 유지, 경합, 화면 복원·실패 롤백, 인증 키 유지 검사를 `go test -race`로 실행합니다.
- Mac: 기존 핵심 검사와 `--check-desktop`의 네 가지 배치, 물리 화면 식별, 수신 순번·재접속, 주화면·맥북 원점 계산을 확인합니다.
- 미리보기는 가상 기기 데이터만 사용하며, 네트워크 연결·입력 주입·실제 화면 변경 없이 새 설정 화면을 확인합니다.
- **아직 실기기 검증이 필요한 항목:** Windows 실제 훅/커서 숨김·왕복, 두 키보드와 마우스의 사용감, AW2525HM DDC/CI, 실제 네 가지 화면 전환, 앱별 한영·스크롤·권한 동작. 빌드/모의 검사는 이 항목의 완료를 뜻하지 않습니다.

## 구현 경계

- Windows `session.go`: 단일 입력/제어권 루프. 네트워크 쓰기는 별도 유한 큐와 기한으로 처리합니다. 진입 ACK 전에는 원격 조작을 시작하지 않습니다.
- `source + epoch + seq`로 방향·전환·입력 순서를 구분하고, 이전 연결/전환의 입력을 거부합니다.
- 읽기·쓰기·활성 입력 기한이 지나거나 입력 큐가 넘치면 키·버튼과 로컬 커서를 복구합니다. 읽기 전용 모니터 조회는 입력 소유권을 바꾸지 않습니다.
- Windows 화면 작업은 별도 작업자로 실행합니다. CCD 스냅샷을 앱 전용 폴더에 보관하고, LG를 남겨 둔 상태에서만 Dell을 비활성화합니다.
- Mac `IncomingControl`은 역방향 입력을 검증합니다. 원격 주입 이벤트에는 표식을 붙여 다시 전송하지 않습니다. 실제 Mac 화면 ID를 경계 정보에 포함합니다.
- TLS 1.3, 기기 인증서 확인, 영속 연결 키를 사용합니다. 기기 확인과 연결 키 입력은 최초 연결 설정이며 입력 내용은 기록하지 않습니다.

외부 근거: [Windows SetDisplayConfig](https://learn.microsoft.com/en-us/windows/win32/api/winuser/nf-winuser-setdisplayconfig), [SetVCPFeature](https://learn.microsoft.com/en-us/windows/win32/api/lowlevelmonitorconfigurationapi/nf-lowlevelmonitorconfigurationapi-setvcpfeature), [AW2525HM 공식 매뉴얼](https://dl.dell.com/content/manual25876081-alienware-25-320hz-gaming-monitor-aw2525hm-user-s-guide.pdf?language=en-us). 양방향 입력과 되먹임 방지 원칙은 [Lan Mouse 설계 문서](https://github.com/feschber/lan-mouse/blob/main/DOC.md)를 참고했으며 해당 코드를 가져오거나 새 라이브러리를 설치하지 않았습니다.
