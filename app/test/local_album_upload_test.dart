import 'package:flutter_test/flutter_test.dart';
import 'package:rwc_app/models/local_album.dart';

void main() {
  test('localAlbumsUploadField serializes local album ids and names', () {
    expect(
      localAlbumsUploadField([
        const LocalAlbumInfo(id: 'album-vue', name: 'VUE'),
        const LocalAlbumInfo(id: 'album-family', name: '家庭'),
      ]),
      '[{"id":"album-vue","name":"VUE"},{"id":"album-family","name":"家庭"}]',
    );
  });
}
