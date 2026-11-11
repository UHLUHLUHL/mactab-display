# 규약 v2 공통 테스트 벡터

[규약 문서](../../docs/mactab/protocol-v2.md)의 바이트 형식(3.2 영상 헤더, 4.2 입력 헤더, 4.3 펜 샘플, 5장 시계 핑)을 맥(Go)과 Android(Kotlin) 구현이 같은 기준으로 확인하기 위한 값이다.

- `vectors.json`: 생성 결과. 양쪽 테스트가 이 파일을 읽는다.
  - `valid`: `fields`를 인코딩하면 `hex`와 바이트 단위로 같아야 하고, `hex`를 디코딩하면 `fields`가 나와야 한다.
  - `invalid`: 디코더가 모두 거부해야 한다.
- `gen.py`: 생성기. Go·Kotlin 구현과 독립적으로 Python 표준 라이브러리만 쓴다.
- 실수 값은 float32로 정확히 표현되는 값만 쓴다. `"NaN"`은 비트 `0x7FC00000`이다.

규약을 바꾸면 `gen.py`를 고치고 다시 생성한다.

```bash
python3 -I testvectors/protocol-v2/gen.py > testvectors/protocol-v2/vectors.json
```

맥 쪽 확인: `server/internal/protov2/vectors_test.go`
