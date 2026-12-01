# viaversion-download-links

Thu thập link tải (và metadata) của mọi build trên [ViaVersion CI](https://ci.viaversion.com/)
và lưu vào `projects/<tên project>.json`.

👉 **[DOWNLOADS.md](DOWNLOADS.md)** — bảng link tải mới nhất của từng project, cập nhật mỗi giờ.

Mỗi artifact trong file JSON có:

| Trường      | Ý nghĩa                                |
| ----------- | -------------------------------------- |
| `url`       | link tải trực tiếp file `.jar`         |
| `file_name` | tên file                               |
| `hash`      | MD5 (Jenkins fingerprint), có thể rỗng |
| `size`      | kích thước (byte)                      |

Mỗi build có `build_number`, `version` (số phiên bản, hoặc commit 7 ký tự với
bản `SNAPSHOT`) và danh sách `artifacts` đã sắp xếp theo kích thước. Mỗi project
có thêm `prev_build_number` — build mới nhất đã xử lý.

## Cách dùng

```bash
go build -o update .
./update                                    # cập nhật tất cả project vào ./projects
./update -only ViaVersion,ViaProxy          # chỉ cập nhật vài project
./update -dir /tmp/projects -concurrency 4  # thư mục khác, ít job song song hơn
./update -links                             # in bảng Markdown các link mới nhất
./update -links -o DOWNLOADS.md             # ghi bảng đó ra file
```

Chạy `./update` bao nhiêu lần cũng được: nó chỉ tải build mới và chỉ ghi file khi
nội dung thật sự thay đổi.

## Cấu trúc

```
main.go                     CLI: đọc flag, chạy các project song song
internal/scraper/
  api.go                    query Jenkins (?tree=...) lấy build + artifact
  jenkins.go                HTTP client keep-alive, HEAD (size), fingerprint (MD5)
  model.go                  struct JSON, tách version, sắp xếp
  sync.go                   cập nhật tăng dần / backfill, gộp build
  store.go                  đọc/ghi file JSON nguyên tử
  prune.go                  xoá file của job đã biến mất khỏi CI
  links.go                  sinh bảng DOWNLOADS.md
```

## Cách hoạt động

1. `GET https://ci.viaversion.com/api/json?tree=jobs[name]` — danh sách job.
2. Mỗi job: một request lấy `lastBuild.number`, rồi **một request duy nhất** trả
   về các build mới kèm danh sách artifact của chúng.
3. Mỗi artifact của build mới cần 2 request (`HEAD` để lấy `size`, trang
   `*fingerprint*` để lấy MD5). Các request này chạy song song, tối đa 32 cùng
   lúc trên kết nối keep-alive dùng chung.
4. Trộn vào file JSON hiện có, sắp xếp theo `build_number`, ghi nguyên tử.

So với bản Python cũ (3 request cho *mỗi* build cộng 2 request cho *mỗi*
artifact, tuần tự từng project): lần chạy đầu nhanh hơn ~4×, và các lần chạy
hàng giờ chỉ còn vài request cho mỗi project (thường **dưới 1 giây** mỗi project).

Những build còn thiếu (lần chạy đầu, hoặc sau thời gian dài không chạy) được tải
riêng từng build, cũng song song.

## Ghi chú

- Jenkins giới hạn tối đa 100 build cho một request `?tree=builds[...]{0,N}`.
- Vài build đã bị xoá khỏi CI; chúng được bỏ qua và lần chạy sau thử lại.
- Vài job đã bị xoá khỏi CI. File JSON của chúng bị xoá ở lần chạy đầy đủ
  (`./update`, không kèm `-only`), vì link của chúng đã chết; lịch sử vẫn còn
  trong git. Nếu job xuất hiện lại, file được tạo lại từ đầu.
- Chạy `./update -only ...` sẽ không xoá file nào (chỉ cập nhật đúng project
  được chọn), nên có thể dùng để kiểm tra riêng một project.
- Build đang chạy (`building: true`) chưa có danh sách artifact đầy đủ nên không
  được lưu; lần chạy sau sẽ lấy lại khi build xong.
- File JSON giữ đúng định dạng cũ (indent 4 dấu cách, không có newline cuối) để
  diff git nhỏ; file không đổi thì không bị ghi lại (mtime cũng không đổi).
- Mỗi build chỉ có một entry: bản Python cũ đôi khi ghi trùng một build hai lần,
  các bản trùng được gộp lại (giữ entry nhiều thông tin nhất) ở mỗi lần ghi.
- Workflow GitHub Actions chạy mỗi giờ: `go test`, build, cập nhật `projects/`,
  tạo lại `DOWNLOADS.md`, rồi commit nếu có thay đổi.
