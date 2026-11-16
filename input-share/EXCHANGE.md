# MacTab Mac↔Windows 클립보드·파일 드래그앤드롭 설계 및 메인 인계

작성: 2026-11-14 KST · 설계 버전: 1.0

상태: 기능·UX·통신·통합 설계 완료. 구현 및 실기기 검증 전. 네이티브 드래그 인계에는 선행 검증 게이트가 있다.

## 0. 메인 작업자에게

이 문서는 별도 대화에서 추가된 클립보드 공유, 파일·폴더 전송, 화면 경계를 넘는 드래그앤드롭 요구를 인계한다. 메인에서 진행 중인 양방향 입력·화면 구성 작업에 추가한다. 이 문서 작성 과정에서 프로젝트 소스, 설치본, 실행 프로세스는 변경하지 않았다.

- 프로젝트: `/Users/dlgksdnf/Desktop/MacTab`
- 허용 통합 영역: 독립 `input-share` 모듈의 Mac Swift 앱 및 Windows Go 에이전트.
- 보호 대상: Claude의 UI polish 작업, Mac·갤럭시탭 설치본, 모니터 스트리밍·펜 경로. 이 추가 기능을 이유로 공용 MacTab 앱을 다시 빌드·설치하지 않는다.
- 메인 작업이 이미 수정한 코드가 있으면 해당 최신 인터페이스에 맞춘다. 이 문서의 사전 코드 관찰을 근거로 변경을 되돌리지 않는다.
- 가장 먼저 `G0` 검증을 수행한다. 원본 드래그 이미지와 버튼 상태를 자연스럽게 인계하는 것이 확인된 다음 전체 전송 엔진을 연결한다.
- 클립보드 공유만으로 네이티브 드래그앤드롭 완료를 대신하지 않는다.

사용자가 메인에 전달할 수 있는 문장:

> 이 문서의 Mac↔Windows 클립보드·파일 전송·드래그앤드롭 설계를 현재 독립 Input Share 구현에 반영해 줘. Claude의 UI polish 버전은 그대로 유지하고, G0 네이티브 드래그 인계부터 검증해 줘.

## 1. 요구와 설계 결정

### 1.1 사용자가 요청한 결과

1. Windows와 Mac 양쪽에 연결된 마우스·키보드로 어느 컴퓨터든 조작한다.
2. Universal Control처럼 실제 커서가 화면 경계에서 자연스럽게 넘어간다.
3. 텍스트·이미지·파일·폴더를 쉽게 복사/붙여넣기 한다.
4. 파일을 잡은 채 경계를 넘어 상대 컴퓨터의 Finder·탐색기·바탕화면에 놓을 수 있다.
5. 잡고 있는 파일의 이미지가 경계에서 갑자기 사라지거나 바뀌지 않는다.
6. 큰 이미지와 OS별 폴더 아이콘 차이를 처리한다.
7. 기존 UI polish 설치본과 독립 개발 중인 Input Share를 구분한다.

### 1.2 이 문서에서 정한 구현 정책

아래는 구현을 구체화하기 위한 제안된 기본 정책이다. 사용자가 모두 별도로 승인한 기정 사실로 표현하지 않는다.

- **기본 전송은 복사다.** 드래그 성공·실패와 관계없이 원본을 자동 삭제하지 않는다. ‘원본 삭제를 포함한 이동’은 별도 후속 기능이다.
- **잡고 있는 동안에는 출발 쪽 표현을 유지한다.** 놓은 후 도착 OS가 자신의 파일 아이콘을 표시한다.
- 원본 파일, 클립보드의 실제 이미지, 드래그용 작은 미리보기는 서로 다른 데이터다.
- 파일 데이터의 본격적인 전송은 드롭 또는 붙여넣기로 실제 소비가 시작될 때 수행한다. 경계에서는 메타데이터·미리보기를 우선 준비한다.
- 드래그 인계 준비가 끝나기 전에는 커서를 반대편으로 먼저 넘겨 빈 드래그를 만들지 않는다.
- 1차 지원 범위는 Finder·탐색기의 실제 파일·폴더와 양쪽 바탕화면이다. 다른 앱이 생성하는 가상 파일·첨부파일은 호환성 검증 후 확장한다.
- 초기 기능의 취소와 재시도는 지원한다. 네트워크 단절 후 자동 재드롭·자동 재붙여넣기는 하지 않는다.

### 1.3 초기 완료 범위와 후속 범위

| 초기 완료에 포함 | 후속 확장 |
|---|---|
| 양방향 텍스트·일반 이미지 클립보드 | RTF·HTML·앱 전용 복합 클립보드 |
| 실제 파일·폴더 복사/붙여넣기 | 원본 삭제를 포함한 이동 |
| Finder↔탐색기/바탕화면 네이티브 파일 드래그 | 메일·브라우저·사진 앱의 모든 가상 파일 |
| 단일·복수 선택, 빈 폴더, 한글 이름 | 권한·ACL·확장 속성의 완전한 OS 간 복제 |
| 드래그 미리보기 연속성, 진행률·취소 | 중단 지점부터의 자동 전송 재개 |
| Retina·혼합 배율 대응 | HDR·광색역 클립보드의 완전한 색상 호환 |

가상 파일을 아직 지원하지 않는 앱에서는 해당 드래그를 명시적으로 거절한다. 파일명이 적힌 텍스트만 보내거나 별도 전송 창으로 바꾸고 동일한 기능이라고 표시하지 않는다.

## 2. 사용 환경과 화면 구성의 경계

| 물리 화면 | 연결·용도 |
|---|---|
| 왼쪽 LG 27GP850 | 항상 Windows |
| 정면 Dell Alienware AW2525HM | Windows는 DP, Mac은 HDMI 2 |
| MacBook 내장 화면 | Dell 아래에 펼쳐 두거나 클램쉘 시 비활성 |

입력·드래그는 메인의 화면 구성 관리자가 제공하는 **실제로 보이는 화면과 유효한 맞닿은 경계**를 사용한다.

| 구성 | 드래그 경계 |
|---|---|
| Windows가 LG·Dell 사용, MacBook 펼침·공유 켬 | Dell 아래 ↔ MacBook 위 |
| Mac이 Dell에서 클램쉘 사용 | LG 오른쪽 ↔ Dell 왼쪽 |
| Mac이 Dell과 MacBook을 함께 사용 | 저장된 세 화면 배치에서 실제로 맞닿은 경계 |
| Windows 듀얼과 MacBook을 독립 사용·공유 끔 | 자동 경계 드래그·진입 시 클립보드 동기화 비활성 |

드래그 중 화면 구성·모니터 입력 소스가 바뀌면 먼저 드래그를 취소하고 버튼을 해제한 뒤 화면을 재구성한다. 드롭이 이미 수락되어 파일을 전송 중이면 화면 배치 변화와 무관하게 해당 전송 작업을 유지한다.

일반적인 커서 이동·파일 드래그 경계 통과마다 DP↔HDMI 2를 전환하지 않는다. 모니터 입력 소스는 사용 구성 변경 시에만 다룬다.

## 3. 세 종류의 ‘소유자’를 분리한다

`gestureOwner`, `fileOwner`, `destination`을 같은 컴퓨터로 가정하면 양방향 사용에서 실패한다.

| 물리 입력 장치 | 파일을 잡은 곳 | 놓을 곳 | 파일 데이터 방향 |
|---|---|---|---|
| Windows 마우스 | Windows 탐색기 | Mac Finder | Windows→Mac |
| Mac 마우스·트랙패드 | Mac Finder | Windows 탐색기 | Mac→Windows |
| Windows 마우스 | 원격 조작 중인 Mac Finder | Windows 탐색기 | Mac→Windows |
| Mac 마우스·트랙패드 | 원격 조작 중인 Windows 탐색기 | Mac Finder | Windows→Mac |

- `gestureOwner`: 현재 버튼을 누른 물리 입력 세트. 드래그가 끝날 때까지 유지한다.
- `fileOwner`: 파일을 실제로 읽을 수 있는 OS·앱 쪽 피어.
- `destination`: 현재 커서·네이티브 드래그가 있는 OS와 화면.
- `dragId`: 경계를 여러 번 왕복해도 유지하는 논리 드래그 ID.
- `handoffGeneration`: 이번 경계 인계 시도마다 증가한다.
- `layoutRevision`: 경계 판정에 사용한 화면 구성 세대.

기존처럼 ‘내가 보낸 입력은 내가 가진 파일’이라고 가정하지 않는다. 두 번째 마우스가 움직여도 진행 중인 드래그의 물리 버튼 소유권을 자동으로 빼앗지 않는다. 어느 쪽의 긴급 복귀·Esc든 논리 드래그는 취소할 수 있다.

수신해 주입한 이벤트는 다시 전송하지 않는다. 네이티브 드래그 API가 생성한 이벤트도 주입 태그를 유지한다.

## 4. 드래그 이미지의 표시 규칙

### 4.1 출발 모양을 유지하고 드롭 후 대상 OS의 아이콘을 따른다

예: Mac에서 파란 폴더를 잡아 Windows로 가져오면, 버튼을 누른 동안에는 파란 폴더 미리보기가 이어진다. 복사를 마친 폴더는 Windows 탐색기가 자신의 아이콘으로 표시한다.

경계에서 대상 OS의 폴더 그림으로 교체하지 않는다. 사용자 설정에 따라 다른 모습으로 바꿀 수 있는 설계로 만들더라도 초기 기본값은 출발 모양 유지다.

### 4.2 화면 표시 크기와 비트맵 해상도를 분리한다

미리보기에는 아래 정보를 함께 저장한다.

```text
PreviewDescriptor
  previewId
  origin: native-image | source-thumbnail | source-icon
  encodedFormat: png
  encodedBytes
  pixelWidth, pixelHeight
  displayWidthLu, displayHeightLu
  hotspotXLu, hotspotYLu
  selectedRootCount
  selectionBadgeIncluded
  contentDigest
```

- `Lu`는 프로토콜의 공통 UI 논리 단위다. Mac 포인트와 Windows DIP의 기본 대응을 1:1로 두고, 각 OS의 backing scale로 실제 픽셀을 계산한다.
- 이는 Retina에서 크기가 두 배가 되는 오류를 막기 위한 규칙이다. 서로 다른 모니터에서 절대 물리 길이까지 동일하다고 보장하지 않는다.
- 비트맵을 다운샘플해도 `displayWidthLu/displayHeightLu`는 자동으로 줄이지 않는다.
- 이미지의 좌상단과 커서 사이의 오프셋인 hotspot을 유지한다. hotspot이 이미지 밖에 있을 수도 있으므로 무조건 0~1 범위로 잘라내지 않는다.
- 표시 크기를 `r`배로 변경할 때 이미지 크기와 hotspot 모두 같은 `r`배를 적용한다.

```text
imageOriginLu = cursorPositionLu - hotspotLu
pixelSize = displaySizeLu × destinationBackingScale
```

따라서 커서가 이미지 중앙으로 재정렬되거나 반대편으로 이동하는 일이 없어야 한다.

### 4.3 큰 이미지와 거대한 드래그 그림

- 원본 사진·PDF 전체를 드래그 미리보기 데이터로 전송하지 않는다.
- 가능한 원본 드래그 그림을 읽고, 필요하면 bounded thumbnail 방식으로 축소 인코딩한다.
- 전체 고해상도 이미지를 먼저 디코딩한 뒤 줄이는 구현을 피한다. 원본 크기 확인과 제한된 크기의 썸네일 생성 경로를 사용한다.
- 화면에 지나치게 큰 드래그 그림이 생긴 경우에는 원본 쪽의 경계 준비 구간에서 이미지와 hotspot을 함께 부드럽게 축소한다. 상대 화면에서 처음 나타나는 순간에 갑자기 줄이지 않는다.
- 원본 네이티브 이미지의 표시 크기를 변경할 수 없으면, 우선 전송 해상도만 줄여 같은 표시 크기로 인계한다. 제한 때문에 인계를 거절해야 하는 상황을 임의의 generic 아이콘으로 숨기지 않는다.

초기 예산은 구현 시작값이며 실측 성능 보장이 아니다.

| 항목 | 초기 예산 |
|---|---|
| 드래그 미리보기 인코딩 | PNG, 최대 256 KiB |
| 수신 디코딩 | 최대 1024×1024 및 RGBA 4 MiB |
| 일반적인 단일 아이템 표시 | 긴 변 128 Lu 이내 권장 |
| 긴 파일명 | 시각적으로 말줄임, 실제 이름은 보존 |
| 큰 전체 선택 그림 | 최대 320×192 Lu의 합성 미리보기 권장 |

예산 안에 들어오지 않으면 단계적으로 다운샘플한다. 예산 검사 전에 무제한 메모리를 할당하지 않는다. 드래그용 이미지 축소는 전송할 실제 파일이나 이미지 클립보드의 화질을 낮추는 동작이 아니다.

### 4.4 복수 선택과 표시 중복

- 파일 여러 개는 작은 대표 스택·선택 개수로 표현한다. 모든 파일의 전체 썸네일을 전송하지 않는다.
- 선택 개수는 폴더 내부 파일 수가 아닌 사용자가 선택한 최상위 항목 수다.
- 선택 개수 배지는 한 번만 그린다.
- 대상 OS가 복수 아이템의 그림을 자동으로 펼치거나 기본 아이콘으로 교체하는 동작도 확인한다. 하나의 합성 그림을 쓸 때 나머지 아이템의 기본 그림이 겹치지 않게 native adapter가 관리한다.
- 복사 가능 `+`·금지 커서는 가능한 한 도착 OS의 네이티브 드롭 효과를 사용한다. 원본 이미지에 같은 효과가 구워져 있으면 중복 표시되지 않게 분리한다.
- PNG의 알파 처리 방식은 각 OS 어댑터에서 변환한다. 검은 테두리·이중 그림자·반투명 가장자리의 어두워짐을 확인한다.

Windows 드래그 이미지 API는 bitmap과 offset을 받으며 알파 처리 조건이 있다. 실제 변환은 공식 계약을 따른다. [Microsoft IDragSourceHelper](https://learn.microsoft.com/en-us/windows/win32/api/shobjidl_core/nn-shobjidl_core-idragsourcehelper), [InitializeFromBitmap](https://learn.microsoft.com/en-us/windows/win32/api/shobjidl_core/nf-shobjidl_core-idragsourcehelper-initializefrombitmap)

## 5. 네이티브 드래그의 수집과 생성

### 5.1 원본 OS의 드래그 세션은 네트워크 객체로 옮기지 않는다

두 OS의 드래그 객체를 직접 직렬화하지 않는다. 파일 선택·미리보기·허용 작업을 공통 descriptor로 읽고, 도착 OS에 대응하는 네이티브 드래그를 만든다. 논리적으로 하나의 `dragId`로 연결한다.

커서 옆에 그림만 띄우고 전송창에 떨어뜨리는 방식은 네이티브 파일 드래그 완료로 보지 않는다. 도착한 Finder·탐색기의 폴더 강조와 실제 드롭 수락이 작동해야 한다.

### 5.2 출발 쪽 수집

- 화면 구성 관리자가 정한 유효 경계에만 좁은 드래그 수신 영역을 둔다.
- 일반 커서·클릭은 그대로 통과시킨다. 등록된 네이티브 파일 드래그 이벤트에서만 `DragSourceAdapter`가 선택을 확인한다.
- 버튼이 눌렸다는 사실이나 오래된 클립보드 파일 목록만으로 파일 드래그를 추정하지 않는다.
- 출발 앱이 제공하는 파일 URL/파일 목록, 허용 작업, 이미지·위치를 수집한다.
- 네이티브 드래그 수명 동안 참조가 유효한지 확인하고, 참조를 더 오래 보관해야 할 때는 지원되는 방식으로 확보한다.
- 초기 수락 효과는 `copy`만 사용한다. Windows의 move·delete-on-paste 계약을 잘못 반환해 원본을 삭제하지 않는다.

### 5.3 macOS 어댑터

후보 API는 AppKit의 `NSDraggingDestination/NSDraggingInfo`, `NSDraggingItem`, `NSView.beginDraggingSession`이다. 도착 쪽 파일 생성에는 `NSFilePromiseProvider` 또는 준비된 로컬 파일 URL을 사용한다.

AppKit은 드래그 목적지에 세션 정보를 제공하고, 파일 약속으로 나중의 파일 제공을 표현할 수 있다. 이것이 임의의 Finder 드래그를 언제든 전역으로 읽거나, 버튼을 놓지 않은 채 다른 세션으로 바꿀 수 있다는 증거는 아니다. 이 인계는 G0 실기기 검증 대상이다. [Apple NSDraggingInfo](https://developer.apple.com/documentation/appkit/nsdragginginfo), [Apple file promises](https://developer.apple.com/documentation/appkit/supporting-drag-and-drop-through-file-promises)

### 5.4 Windows 어댑터

- `RegisterDragDrop/IDropTarget`로 경계의 원본 Shell 드래그를 받는다.
- 실제 파일 수집에는 `CF_HDROP`을 우선 지원한다.
- 도착 쪽은 `IDataObject/IDropSource/DoDragDrop`과 드래그 이미지 helper를 사용한다.
- 원격 파일은 `FileGroupDescriptorW/FileContents`와 스트림 또는 준비된 로컬 파일 목록으로 제공한다.
- COM 호출은 전용 STA 스레드와 메시지 루프에서 실행한다. Go의 입력 훅·복구 루프가 OLE 데이터 요청이나 네트워크 전송에 막히지 않게 한다.
- 원본 drag bitmap을 지원되는 방식으로 얻을 수 있는지 먼저 확인한다. 문서화되지 않은 private format의 메모리 레이아웃을 추측해서 읽지 않는다.

Shell은 실제 파일과 가상 파일에 서로 다른 데이터 형식을 제공하며, 비동기 데이터 객체 경로도 문서화하고 있다. 대상 앱이 모든 경로를 지원한다고 가정하지 않는다. [Microsoft Shell data scenarios](https://learn.microsoft.com/en-us/windows/win32/shell/datascenarios), [Shell clipboard formats](https://learn.microsoft.com/en-us/windows/win32/shell/clipboard)

### 5.5 원본 이미지를 얻을 수 없을 때

`source-thumbnail`이나 `source-icon`은 실제 원본 그림과 동일하다고 단정할 수 없다. 다음 정책을 적용한다.

1. Finder·탐색기를 기준으로 원본 그림 또는 외관상 연속적인 재구성이 가능한지 검증한다.
2. 외관이 달라지는 fallback이 필요하면 이를 별도 호환성 상태로 기록한다.
3. 사용자가 중요하게 요청한 연속성을 만족하지 못하면 기본 지원으로 표시하지 않는다.
4. 전달 UI나 붙여넣기 기능으로 자동 대체하고 네이티브 드래그가 완료됐다고 보고하지 않는다.

## 6. 드래그 상태와 경계 인계

입력 제어권과 드래그 수명은 연결되지만 같은 상태 변수를 공유하지 않는다.

| 상태 | 의미 | 허용되는 다음 동작 |
|---|---|---|
| `Idle` | 파일 드래그 없음 | 출발 OS의 실제 파일 드래그 확인 |
| `LocalDrag` | 출발 OS에서 파일을 잡고 이동 | 경계 접근, 로컬 드롭, 취소 |
| `Preparing` | 미리보기·파일 참조·대상 수신 준비 | 준비 완료, 경계에서 이탈, 타임아웃 |
| `RemoteDrag` | 대상 OS에 네이티브 드래그가 활성 | 이동, 추가 경계 왕복, 드롭, 취소 |
| `DropAccepted` | 대상이 복사 드롭을 수락 | 파일 소비·전송 시작 |
| `Transferring` | 데이터 요청·수신 진행 | 완료, 취소, 실패 |
| `Completed` | 계약 범위의 데이터 전달 완료 | 참조·캐시 정리 |
| `Cancelled/Failed` | 인계 또는 전송 중단 | 버튼 해제, 임시 자원 정리 |

상태 전이:

```text
Idle → LocalDrag → Preparing → RemoteDrag → DropAccepted → Transferring → Completed
          │            │           │                          │
          └─cancel─────┴─timeout───┴─cancel/failure──────────┴→ Cancelled/Failed

RemoteDrag → Preparing(next handoffGeneration) → RemoteDrag
```

### 6.1 2단계 인계

1. 출발 네이티브 수신 영역이 파일 선택을 확인한다.
2. `drag.offer`와 preview를 전송한다. 아직 출발 드래그의 표시·참조를 제거하지 않는다.
3. 대상은 화면·세대·파일 형식·미리보기를 검증하고 네이티브 세션 생성 준비를 한다.
4. `drag.prepared`를 받으면 메인 입력 엔진과 함께 인계를 commit한다.
5. **파일·표현 수집 완료 → 출발 네이티브 드래그 종료/분리 → 대상 네이티브 드래그 활성 → 표시 인계**의 플랫폼별 순서를 G0에서 확정한다.
6. 입력 엔진이 대상 활성 상태를 확인한 뒤 대기 중 이동을 적용한다.
7. 버튼 up은 활성 네이티브 드래그에 한 번만 전달한다.

`Preparing`의 파일·미리보기 준비 기한은 입력 엔진의 짧은 진입 ACK 기한과 구분한다. 준비 단계에서는 입력 epoch를 예약할 수 있지만 기존 `entering` 타이머를 먼저 시작하지 않는다. `prepared` 이후 실제 입력 commit 시점에 입력 엔진의 진입·활성 lease를 적용한다.

네트워크 메시지만으로 원본·대상 표시를 원자적으로 바꾸는 것은 보장할 수 없다. 준비 절차로 표시 공백을 최소화하고, 느린 연결에서는 경계에 머물며 준비하는 편을 선택한다.

출발 OS에 버튼 up을 먼저 주입하면 원본 파일이 잘못된 위치에 놓일 수 있다. 단순 버튼 해제 코드를 재사용하지 말고 `NativeDragAdapter.detach/cancel` 계약을 사용한다. 물리 버튼 상태와 OS별 합성 드래그 이벤트는 분리해서 관리한다.

### 6.2 거절·취소·왕복

- 준비 완료 전 버튼을 놓으면 인계를 취소한다. 뒤늦은 `prepared`로 드래그를 다시 시작하지 않는다.
- 준비 중 경계에서 돌아오면 대기 작업을 취소하고 가능한 경우 원래 로컬 드래그를 유지한다.
- 상대 화면에 갔다가 다시 돌아와도 파일 참조와 `dragId`는 유지하고 인계 세대만 증가한다.
- 예전 세대의 이동·준비 응답·취소가 현재 드래그에 영향을 주지 않게 검사한다.
- Esc·긴급 복귀·연결 오류·잠자기·화면 제거 시 네이티브 드래그와 논리 버튼을 모두 정리한다.
- 드롭 후 전송은 독립 작업이다. 마우스를 다른 화면으로 움직이거나 클립보드를 새로 복사해도 취소하지 않는다.
- 실제로 취소한 작업만 취소 UI를 표시한다. 단순 마우스 왕복에 반복 알림을 띄우지 않는다.

## 7. 클립보드 공유

### 7.1 형식과 수명

| 데이터 | 공통 표현 | 제공 원칙 |
|---|---|---|
| 텍스트 | UTF-8 문자열 | 내용·공백 보존, OS 경계에서 필요한 줄바꿈 표현만 변환 |
| 일반 이미지 | PNG 또는 native bitmap의 호환 변환 | 픽셀·투명도 보존을 확인, 미리보기 예산과 별도 |
| 파일·폴더 | 원격 offer + 항목 descriptor | 실제 경로 대신 파일 읽기 capability 사용 |
| RTF·HTML·앱 전용 형식 | 후속 | 초기에는 지원 형식만 명확히 표시 |

`clipboardRevision`은 각 출처 피어에서 증가한다. 다른 컴퓨터에서 제공한 값을 로컬의 새 복사로 다시 방송하지 않도록 `originPeer/offerId`와 OS clipboard generation을 함께 저장한다.

새 원격 offer가 생겼다고 양쪽 클립보드를 무조건 덮어쓰지 않는다. 대상 진입 시 사용할 출처의 offer를 선택하고, 그 사이 대상에서 사용자가 직접 복사했다면 해당 로컬 변경을 우선한다. 서로 다른 컴퓨터의 벽시계 시각만으로 최신 값을 결정하지 않는다.

드래그용 pasteboard와 일반 복사/붙여넣기 clipboard를 혼용하지 않는다.

### 7.2 작은 텍스트·이미지

- 변경 시 메타데이터를 알리고, 공유 경계 진입 시 필요한 내용을 가져온다.
- 원격 클립보드 반영 중 대상 사용자의 새 복사가 감지되면 반영을 중단한다.
- 작은 데이터 준비 후 대상 OS의 일반 clipboard에 게시해 기본 붙여넣기 동작을 사용한다.
- Cmd/Ctrl 단축키 매핑은 메인의 입력 정책을 따른다.
- 큰 이미지 clipboard는 별도 전송 예산을 적용한다. 제한을 넘으면 파일로 전달할 수 있음을 안내하고, 원본을 저해상도 썸네일로 몰래 바꾸지 않는다.

### 7.3 파일·폴더 붙여넣기

- 복사 시 항목 목록과 읽기 capability를 전달한다. 전체 파일을 즉시 업로드하지 않는다.
- 대상의 붙여넣기 요청 시 데이터 provider 또는 transfer job이 파일을 준비한다.
- Windows는 Shell의 가상 파일 provider 경로를 우선 검증한다.
- Mac Finder의 일반 clipboard에서는 `NSPasteboardItemDataProvider` 등 실제 호환 경로를 검증한다. 드래그용 `NSFilePromiseProvider`가 일반 clipboard의 Finder 붙여넣기에서도 동일하게 동작한다고 가정하지 않는다.
- 초기 필수 동작은 Finder/탐색기의 Cmd/Ctrl+V다. 우클릭·메뉴 붙여넣기는 provider 호환성을 확인한 경로만 지원한다.
- 큰 파일을 기다리는 동안 입력을 막지 않는다. 준비되지 않은 파일 URL이나 이전 로컬 clipboard를 대신 붙여넣지 않는다.
- shortcut을 보류해 파일 준비 후 재실행하는 경로가 필요하면, 작업 ID와 대상 창을 확인한다. 대상 창이 바뀌었으면 자동 재실행하지 않고 ‘준비됨’으로 알린다.

새 복사는 아직 사용하지 않은 이전 offer를 대체할 수 있다. 이미 드롭·붙여넣기로 시작한 전송 작업의 파일 참조는 완료·취소까지 별도로 유지한다.

## 8. 파일 전송 엔진

### 8.1 선택과 manifest

`selection`은 선택된 최상위 항목만 빠르게 기록한다. 큰 폴더의 전체 파일 목록을 경계 통과 전에 동기적으로 순회하지 않는다.

전체 manifest는 백그라운드에서 생성·검증하고 페이지로 보낸다.

```text
Entry
  entryId
  rootItemId
  relativePath
  kind: file | directory
  sizeBytes: unsigned 64-bit
  modifiedTime: optional
  contentVersion
```

- 원격 피어가 임의의 절대 경로를 요청하는 API를 만들지 않는다.
- 읽기는 이번 명시적 선택에 묶인 만료 가능한 capability로 한정한다.
- 빈 폴더·여러 루트·한글 이름을 보존한다.
- 원본 파일 바이트는 수정하지 않는다. 미리보기 변환과 실제 파일 복사는 분리한다.
- 정규 파일과 폴더를 우선 지원한다. 심볼릭 링크·특수 파일은 초기에는 따라가지 않고 해당 항목을 지원하지 않는다고 알린다. 조용히 누락시키지 않는다.
- 대상 OS에서 불가능한 파일명이나 폴더 내부의 대소문자 충돌은 사전에 확인 가능한 범위에서 알린다. 전송 중 발견하면 해당 작업을 실패 처리하고 자동 이름 변환으로 숨기지 않는다.

### 8.2 파일 데이터와 완료 의미

- 스트리밍하며 수신 바이트 수와 SHA-256을 계산한다. 큰 파일 전체를 메모리에 올리지 않는다.
- 소스가 전송 중 바뀌면 버전·크기·해시 검증으로 실패 처리한다.
- 앱이 관리하는 staging 파일은 `.partial`로 만들고 검증 후 같은 파일시스템 안에서 최종 cache 이름으로 바꾼다.
- 대상 앱에 없는 경로를 진짜 파일처럼 게시하지 않는다.
- Windows Shell·타사 앱이 provider로부터 직접 파일을 작성하는 경우 그 앱의 저장 방식까지 원자적이라고 보장할 수 없다.
- `drop.accepted`는 드롭 수락이며, `transfer.complete`는 약속한 파일 데이터 제공·검증 완료다. 타사 앱이 문서를 열거나 디스크에 최종 저장한 시점과 같다고 표시하지 않는다.
- 같은 전송 요청을 재수신해도 파일을 중복 생성하지 않도록 job ID와 완료 기록으로 멱등 처리한다.

대상 루트에 같은 이름이 있으면 기본값은 ‘둘 다 유지’다. 네이티브 대상이 이름 충돌 UI를 제공하면 그 결정을 따른다. 앱이 직접 파일을 확정하는 경로는 덮어쓰지 않는 이름을 원자적으로 확보한다.

### 8.3 취소·재시도·캐시

- 양쪽 진행 UI에서 취소할 수 있다.
- 취소는 미리보기만 숨기는 동작이 아니다. 요청·stream·provider 대기를 종료하고 임시 파일을 정리한다.
- 원본 파일은 그대로 둔다.
- 최초 버전은 재시도 시 검증된 새 transfer job으로 처음부터 복사한다. 반쯤 받은 데이터를 임의로 이어붙이지 않는다.
- 네트워크 복구 후 사용자 동작 없이 새 드롭이나 붙여넣기를 생성하지 않는다.
- 캐시는 clipboard offer, native provider, 활성 job의 참조가 모두 해제된 뒤에 정리한다.
- clipboard에 파일 URL을 게시한 경우 해당 URL이 살아 있는 동안 시간 제한만으로 파일을 지우지 않는다.
- 실패한 partial 파일과 활성 전송 중인 파일을 구분한다.

## 9. 통신과 입력 지연

### 9.1 채널 분리

논리 채널은 다음과 같다. 현재 입력 규약에 큰 파일이나 base64 미리보기를 끼워 넣지 않는다.

| 채널 | 내용 | 제약 |
|---|---|---|
| 입력 | 이동·버튼·키·기존 제어권 heartbeat | 파일 I/O와 전송 대기를 금지 |
| Exchange control | clipboard offer, drag 준비·commit·취소, 진행 상태 | 작은 메시지, bounded queue |
| Preview | 제한된 PNG attachment | bulk 파일보다 우선, 큰 파일 큐 뒤에 대기 금지 |
| Bulk | manifest 페이지·파일 chunk | 스트리밍, backpressure, 취소 가능 |

메타데이터·미리보기를 같은 보조 연결에서 프레임 단위로 다중화할 수 있지만 bulk 연결은 분리한다. 최소 구성은 기존 입력 연결 + 보조 제어/preview 연결 + bulk 연결이다.

별도 소켓만으로 Wi-Fi 회선 경합이 없어지지는 않는다. bulk 동시성은 처음에 1로 제한하고 bounded chunk와 전송률 제한을 둔다. 필요하면 메인 입력 지연 신호로 bulk를 낮춘다. 입력이 느려졌다는 관찰 없이 큰 성능 실험을 추가하지 않는다.

### 9.2 인증과 동의

- 파일·클립보드 기능은 신뢰 등록된 피어와 암호화된 연결에서만 활성화한다.
- 기존 입력 엔진이 아직 평문·무인증이면 교환 기능을 활성화하지 않는다.
- 메인에서 정한 인증된 peer identity를 재사용한다. 새 연결도 동일 피어에 연결된 것인지 검증한다.
- 데이터 연결의 transfer token은 연결·job을 묶는 용도이며 암호화·피어 인증을 대체하지 않는다.
- 본문·파일 내용·인증 비밀을 로그에 남기지 않는다. 상태·ID·바이트 수·오류 코드만 기록한다.
- 일반 clipboard 원격 제공은 명시적으로 켜진 공유 설정을 따른다. 앱 전용 비밀 형식까지 무차별 복제하지 않는다.

### 9.3 초기 프레임 예산

| 항목 | 제안 시작값 |
|---|---|
| Exchange control JSON | 64 KiB |
| 파일 chunk | 64 KiB |
| 최대 buffered bulk payload | 연결당 4 MiB |
| 동시에 활성 bulk job | 1 |
| 드래그 준비 기한 | 750ms, 기한 내 준비 실패 시 경계를 넘기지 않음 |
| 드래그 중 생존 신호 | 약 100ms |
| 응답 지연 시 버튼·커서 복구 | 메인 입력 엔진의 기존 짧은 lease 정책을 따름 |
| 입력이 없는 대기 상태 | 활성 드래그와 다른 느린 heartbeat 허용 |

이 값들은 사용성 검증으로 조정할 수 있는 구현 시작값이다. 750ms는 목표 지연이 아니라 실패를 무한정 기다리지 않기 위한 상한이다. 보통의 전환은 캐시·사전 준비로 더 빠르게 진행되어야 한다.

### 9.4 메시지 공통 필드

```json
{
  "type": "drag.offer",
  "exchangeVersion": 1,
  "peerSessionId": "authenticated-session",
  "messageId": "uuid",
  "dragId": "uuid",
  "handoffGeneration": 3,
  "inputEpoch": 42,
  "layoutRevision": 17,
  "fileOwnerPeerId": "mac",
  "gestureOwnerPeerId": "windows",
  "destinationPeerId": "windows",
  "sourceDisplayId": "mac-display-stable-id",
  "destinationDisplayId": "windows-display-stable-id",
  "selectionId": "capability-scoped-selection",
  "rootItemCount": 2,
  "allowedOperations": ["copy"],
  "previewId": "sha256:..."
}
```

- 실제 식별자는 별칭이 아닌 인증된 피어 ID를 사용한다.
- 화면 번호 `1/2`나 경계 방향 하나만으로 대상 화면을 고르지 않는다.
- 좌표 형식·화면 revision은 메인의 화면 구성 규약을 따른다.
- peer session, epoch, generation, layout revision이 맞지 않으면 준비 응답·입력을 적용하지 않는다.
- JSON 메타데이터에 원격의 실제 파일 절대 경로를 포함하지 않는다.

주요 메시지:

| 종류 | 메시지 |
|---|---|
| 기능 협상 | `exchange.hello`, `exchange.capabilities` |
| 클립보드 | `clipboard.offer`, `clipboard.request`, `clipboard.applied`, `clipboard.revoke` |
| 드래그 | `drag.offer`, `drag.prepared`, `drag.commit`, `drag.active`, `drag.cancel` |
| 드롭 | `drop.accepted`, `drop.rejected` |
| 전송 | `transfer.request`, `manifest.page`, `transfer.progress`, `transfer.complete`, `transfer.cancel`, `transfer.failed` |
| 작은 이미지 | `preview.request`, binary attachment, `preview.ready` |

feature negotiation에서 `clipboardText`, `clipboardImage`, `filePaste`, `nativeFileDrag`, `folderTransfer`를 분리한다. 한쪽만 지원하면 해당 기능을 자동으로 가능하다고 표시하지 않는다. 새 메시지를 처리하지 못하는 구버전과의 연결은 기존 입력 기능으로 유지한다.

## 10. 메인 입력 엔진과의 통합 계약

기존의 ‘버튼을 누른 동안 일반 경계 전환 금지’ 규칙을 통째로 제거하지 않는다. 텍스트 선택·창 이동까지 다른 컴퓨터로 보내는 오작동을 막아야 한다. 네이티브 어댑터가 확인한 파일 드래그만 별도 경로를 탄다.

필요한 인터페이스의 의미:

```text
LayoutProvider.visibleDisplays() / currentRevision()
LayoutProvider.crossing(pointer, sourceDisplay) -> exact bridge + destination
InputCoordinator.prepareFileDragHandoff(dragId, generation, gestureOwner, bridge)
InputCoordinator.commitFileDragHandoff(...)
InputCoordinator.cancelFileDragHandoff(...)
InputCoordinator.onLogicalButtonUp(...)
InputCoordinator.onEmergencyRelease(...)
InputCoordinator.onWillChangeLayout(...)

NativeDragAdapter.captureSelectionAndPreview(nativeDragInfo)
NativeDragAdapter.prepareIncoming(selection, preview, pointerAnchor)
NativeDragAdapter.detachOutgoing(copyOnly)
NativeDragAdapter.activateIncoming(...)
NativeDragAdapter.cancel(reason)
NativeDragAdapter.onDropAccepted / onDropRejected

ExchangeBroker.publishClipboard / prepareClipboardForTarget
FileTransferService.acquireSelection / requestFiles / cancelJob
PreviewCache.getOrPrepare(previewId)
```

- 드래그 인계와 일반 입력 epoch를 결합하되, 각 파일 전송의 수명은 분리한다.
- 물리·합성 버튼 up이 양쪽 앱에 중복 전달되지 않게 한다.
- stale 취소 메시지로 현재 입력 세트를 해제하지 않는다.
- 파일 전송 worker·native OLE/AppKit 데이터 callback이 긴급 복귀를 막지 않게 한다.
- 대상 네이티브 세션이 활성화되기 전에 원격 버튼 상태를 무작정 재생하지 않는다.

통합 위치 후보는 현재 작업자의 최신 구조에 맞춰 조정한다.

- Mac: `/Users/dlgksdnf/Desktop/MacTab/input-share/mac/Sources/MacTabInputShare` 아래 ExchangeBroker, NativeDragAdapter, ClipboardBridge, TransferService.
- 순수 상태·descriptor 검증: `/Users/dlgksdnf/Desktop/MacTab/input-share/mac/Sources/InputShareCore`.
- Windows: `/Users/dlgksdnf/Desktop/MacTab/input-share/windows` 아래 플랫폼별 clipboard/drag adapter와 공통 transfer broker.
- 화면 구성·입력 복구를 이 추가 모듈에 다시 구현하지 않고 메인의 구현을 호출한다.
- 기존 Go·Swift 도구 체계를 우선 유지한다. 이 설계를 이유로 새 전역 런타임·컴파일러를 설치하지 않는다.

## 11. 선행 검증 G0

G0는 구현 가능성을 확인하는 짧고 좁은 실험이다. 파일 전송 서버 전체를 만들기 전에 수행한다.

### G0-A: 파일 선택·원본 표현 수집

- Finder와 탐색기의 파일·폴더·복수 선택 드래그에서 실제 파일 참조를 읽는다.
- 이미지·표시 크기·hotspot·선택 개수·허용 작업을 확인한다.
- 원본 드래그 이미지에 접근할 수 없는 경우 지원되는 재구성 경로의 실제 외관을 비교한다.
- 원본을 삭제하거나 전역 clipboard를 바꾸지 않는다.

### G0-B: 버튼을 놓지 않은 세션 인계

- 먼저 작은 로컬 테스트 파일과 미리 준비된 대상 파일로 data plane 변수를 제거한다.
- 원본 경계 수신, 출발 세션의 종료/분리, 대상 네이티브 세션 생성 순서를 확인한다.
- 사용자가 버튼을 한 번만 놓아 실제 Finder·탐색기 폴더에 복사되는지 확인한다.
- 경계에서 돌아오기·Esc·준비 전 mouse-up을 확인한다.
- 독립된 두 운영체제의 실제 드래그로 검증한다. 같은 앱 안의 이미지 오버레이 데모만으로 통과 처리하지 않는다.

### G0-C: 두 입력 세트와 스레드

- `gestureOwner != fileOwner`인 두 경우를 포함한다.
- 전용 native drag 루프가 입력 heartbeat·긴급 복귀를 막지 않는지 확인한다.
- 추가 버튼 누름·파일과 무관한 물리 입력이 잘못된 클릭으로 재생되지 않는지 확인한다.

### 통과·실패 기준

G0 통과에는 실제 파일 드롭, 같은 논리 드래그의 연속성, 원본 보존, 버튼 해제가 필요하다.

G0가 실패하면 구현을 완료했다고 보고하지 않는다. 막힌 OS·API·재현 조건과 연속성에 미치는 영향을 메인에 보고한다. 파일 복사/붙여넣기는 별도 capability로 개발할 수 있지만 네이티브 경계 드래그의 대체 완료가 아니다.

## 12. 구현 순서

| 단계 | 산출 동작 | 종료 조건 |
|---|---|---|
| 0 | 기존 소스·UI polish 경계 확인, G0 native proof | 네 방향의 입력 원천/파일 소유 조합에서 인계 메커니즘 확인 |
| 1 | 순수 drag state, descriptor·generation 검증, 작은 preview | 경계·취소·오래된 응답 검사가 통과 |
| 2 | 인증된 exchange/bulk와 clipboard 텍스트·이미지 | echo loop·덮어쓰기 경합 없이 양방향 붙여넣기 |
| 3 | 파일·폴더 clipboard와 transfer job | 빈 폴더·한글·큰 파일·취소·해시 검증 통과 |
| 4 | native drag와 transfer provider 결합 | Finder↔탐색기 실제 드롭과 다중 화면 왕복 통과 |
| 5 | 진행 UI·오류 표현·모드 전환 통합 | 사용자 환경의 화면 구성에서 종료 조건 확인 |

각 단계는 해당 동작이 보이는 최소 구현으로 진행한다. 전체 구현을 마친 뒤에야 native feasibility를 확인하는 순서를 피한다.

## 13. 필수 검증 목록

### 자동 검사

- signed hotspot과 mixed scale 계산, 예산·dimension·알파 변환.
- stale epoch/generation/layout rejection 및 commit·cancel 중복 처리.
- 준비 중 mouse-up·타임아웃 후 late prepared 무시.
- native provider 요청 중 교환 연결 종료·bulk 정체 시 입력 복구.
- clipboard origin echo 억제와 대상의 새 로컬 복사 보존.
- 선택 capability 바깥 경로 요청·상대 경로 이탈·충돌·부족한 디스크 처리.
- 수신 해시 불일치·소스 변경·취소 시 partial 정리.
- 최신 클립보드 교체·화면 구성 변경 이후에도 이미 시작한 독립 job의 올바른 수명.

### 실제 Mac·Windows에서 확인

1. 3장의 네 가지 `gestureOwner/fileOwner` 조합 모두.
2. 파일 하나, 폴더 하나, 여러 선택, 빈 폴더, 한글 이름.
3. Retina↔Windows 배율 차이와 큰 원본 드래그 그림.
4. Mac 폴더의 출발 모양 유지, 도착 후 대상 OS 아이콘 표시.
5. 커서·이미지 잡는 위치가 경계에서 튀지 않음, 그림·배지 중복 없음.
6. 여러 번 왕복, 유효한 경계 구간, 도착 화면 ID의 정확성.
7. 놓기 가능/불가 커서와 폴더 강조가 실제 드롭 결과와 일치.
8. 드롭 직전 Esc, 준비 중 버튼 해제, Wi-Fi 단절, 상대 종료.
9. 큰 파일 전송 중 커서·키 입력과 긴급 복귀.
10. 기존 세 화면 사용 구성, 클램쉘, 독립 사용 모드와 복귀.
11. 파일의 내용 보존·원본 보존·진행률·취소 결과.

자동 검사 통과나 Mac에서 Windows 실행 파일이 생성됐다는 사실만으로 실제 Windows OLE·Finder 드래그 UX를 검증했다고 보고하지 않는다. 검증 로그에는 원본 파일 내용이나 clipboard 본문을 남기지 않는다.

## 14. 자료와 재사용 판단

### 공식 API 및 제품 문서

- [Apple NSDraggingInfo](https://developer.apple.com/documentation/appkit/nsdragginginfo): 드래그 목적지에서 세션 정보를 받는 API.
- [Apple NSDraggingSession](https://developer.apple.com/documentation/appkit/nsdraggingsession): AppKit 네이티브 드래그 세션.
- [Apple 파일 약속 샘플](https://developer.apple.com/documentation/appkit/supporting-drag-and-drop-through-file-promises): 미래 파일을 비동기로 제공하는 구조. 일반 clipboard와 드래그 pasteboard는 구분해야 한다.
- [Microsoft Shell 데이터 전송](https://learn.microsoft.com/en-us/windows/win32/shell/datascenarios): 실제 파일·가상 파일·stream·비동기 데이터 객체의 계약.
- [Microsoft Shell clipboard 형식](https://learn.microsoft.com/en-us/windows/win32/shell/clipboard): CF_HDROP와 FileDescriptor/FileContents 계열.
- [Microsoft IDragSourceHelper](https://learn.microsoft.com/en-us/windows/win32/api/shobjidl_core/nn-shobjidl_core-idragsourcehelper): 네이티브 드래그 이미지 제공.
- [Microsoft InitializeFromBitmap](https://learn.microsoft.com/en-us/windows/win32/api/shobjidl_core/nf-shobjidl_core-idragsourcehelper-initializefrombitmap): bitmap·alpha 처리 조건.
- [ShareMouse 기능](https://www.sharemouse.com/features/): 양방향 입력, 공유 디스플레이, clipboard·파일 drag 기능을 안내한다.
- [Logitech Flow 안내](https://support.logi.com/hc/en-in/articles/1500005634742-What-is-Logitech-Flow-and-how-do-I-set-it-up-and-troubleshoot-it): 파일 copy/paste를 안내하며 컴퓨터 간 파일 drag/drop은 지원하지 않는다고 명시한다.

### 확인한 기존 구현

[deskdrop](https://github.com/dunstorm/deskdrop)은 Mac↔Windows 파일·폴더·텍스트·이미지 clipboard 교환을 제공한다고 설명한다. README는 Windows virtual files와 Mac NSPasteboardItem data provider를 통한 지연 제공, 로컬 cache와 진행 UI를 설명한다. 저장소의 [라이선스 파일](https://raw.githubusercontent.com/dunstorm/deskdrop/main/LICENSE)은 MIT다.

이는 clipboard의 OS별 provider 구현을 좁게 살펴볼 실제 소스 후보다. 이 설계 작성 중 설치하거나 실행하지 않았고, 실제 호환성을 검증하지 않았다. Rust 기반 별도 프로그램을 현재 Go·Swift 프로젝트에 무조건 추가하지 않는다. 필요한 구현 원리를 확인한 뒤 코드 재사용 시 해당 파일의 라이선스·출처 표시를 검토한다. README의 ‘새 복사 시 이전 다운로드 취소’ 정책은 이 문서의 독립 job 수명 정책과 다르므로 그대로 채택하지 않는다.

[Deskflow #10331](https://github.com/deskflow/deskflow/issues/10331)에는 작성자가 Mac↔Mac 경계 파일 드래그 구현을 제안했으나, 메인테이너는 파일 전송이 프로젝트 범위 밖임을 설명한다. 이 글은 현재 Deskflow가 Windows↔Mac 네이티브 파일 드래그를 완성했다는 근거가 아니다. 본 설계에 바로 채택할 공개 구현을 확인하지 못했으므로 G0를 유지한다.

## 15. 메인 인계 시 지켜야 할 보고 기준

- 이 문서는 추가 기능의 설계이며 동작하는 구현·배포본이 아니다.
- 미리보기 표시·native drop 수락·실제 파일 전송 완료를 구분해 보고한다.
- 원본 이미지 확보 실패·일부 앱 미지원·실기기 미검증을 숨기지 않는다.
- 입력 안정성 수정을 드래그 기능 때문에 후퇴시키지 않는다.
- 화면 구성 관리와 파일 전송 상태를 중복 구현하지 않는다.
- Claude의 UI polish 앱과 갤럭시탭 설치본은 보호한다.
- 구현에 필요한 파일을 좁게 수정하고, 검증된 단계까지만 완료로 표시한다.
