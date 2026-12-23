import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:photo_manager/photo_manager.dart';
import 'package:rwc_app/models/node_user.dart';
import 'package:rwc_app/models/photo.dart';
import 'package:rwc_app/models/shared_album.dart';
import 'package:rwc_app/models/timeline_photo.dart';
import 'package:rwc_app/services/api_service.dart';
import 'package:rwc_app/services/photo_selection.dart';
import 'package:rwc_app/widgets/album_sharing.dart';

final _at = DateTime.utc(2026, 9, 1, 8);

Photo _photo(String id,
        {String owner = '', String asset = '', int w = 40, int h = 30}) =>
    Photo(
      id: id,
      filename: '$id.jpg',
      mimeType: 'image/jpeg',
      size: 1,
      width: w,
      height: h,
      takenAt: _at,
      createdAt: _at,
      checksum: id,
      hasThumb: true,
      clientAssetId: asset,
      ownerName: owner,
    );

AssetEntity _asset(String id) => AssetEntity(
    id: id,
    typeInt: 1,
    width: 40,
    height: 30,
    createDateSecond: _at.millisecondsSinceEpoch ~/ 1000);

SharedAlbum _album({AlbumRole? role = AlbumRole.owner, String owner = ''}) =>
    SharedAlbum(
      id: 'a1',
      name: '出游',
      coverPhotoId: '',
      createdBy: '',
      createdByName: '',
      createdAt: _at,
      updatedAt: _at,
      photoCount: 2,
      myRole: role,
      ownerName: owner,
    );

/// A node of three users where I am [me].
class _Node extends ApiService {
  _Node(this.me, {this.users = const ['老板', '小李', '小王']}) : super('http://x');

  final String me;
  final List<String> users;
  final roles = <String, AlbumRole>{'老板': AlbumRole.owner};
  bool everyone = false;
  final added = <String, List<String>>{};

  List<AlbumMember> get _members => [
        for (final e in roles.entries)
          AlbumMember(userId: e.key, name: e.key, role: e.value)
      ];

  @override
  Future<List<NodeUser>> getNodeUsers() async => [
        for (final u in users)
          NodeUser(id: u, name: u, isAdmin: u == '老板', isMe: u == me)
      ];

  @override
  Future<List<AlbumMember>> getAlbumMembers(String albumId) async => _members;

  @override
  Future<List<AlbumMember>> setAlbumMember(
      String albumId, String userId, AlbumRole role) async {
    roles[userId] = role;
    return _members;
  }

  @override
  Future<List<AlbumMember>> removeAlbumMember(
      String albumId, String userId) async {
    roles.remove(userId);
    return _members;
  }

  @override
  Future<void> setAlbumForEveryone(String albumId, bool on) async =>
      everyone = on;

  @override
  Future<List<SharedAlbum>> getAlbums() async => [
        _album(),
        SharedAlbum.fromJson({
          'id': 'v1',
          'name': '只能看的',
          'created_at': '2026-09-01T00:00:00Z',
          'updated_at': '2026-09-01T00:00:00Z',
          'my_role': 'viewer',
        }),
      ];

  @override
  Future<void> addPhotosToAlbum(String albumId, List<String> photoIds) async =>
      added[albumId] = photoIds;
}

Future<void> _pumpPanel(WidgetTester t, _Node node, SharedAlbum album,
    {VoidCallback? onLeft}) async {
  await t.pumpWidget(MaterialApp(
    home: Scaffold(
        body: SingleChildScrollView(
            child: AlbumSharingPanel(api: node, album: album, onLeft: onLeft))),
  ));
  await t.pumpAndSettle();
}

void main() {
  test("someone else's photo from the same second is not my backup", () {
    final merged = TimelinePhoto.mergeTimeline(
        [_asset('mine')], [_photo('theirs', owner: '小李')], const {});
    expect(merged.map((p) => p.source),
        unorderedEquals([PhotoSource.localOnly, PhotoSource.remoteOnly]));
    expect(
        TimelinePhoto.mergeTimeline(
                [_asset('mine')], [_photo('stored', asset: 'mine')], const {})
            .single
            .source,
        PhotoSource.synced);
  });

  test('only my own, stored photos can go in an album', () {
    TimelinePhoto tp(Photo? server, {AssetEntity? local}) => TimelinePhoto(
        localAsset: local,
        serverPhoto: server,
        source: local == null ? PhotoSource.remoteOnly : PhotoSource.synced);
    expect(
        shareablePhotoIds([
          tp(_photo('own')),
          tp(_photo('theirs', owner: '小李')),
          tp(null, local: _asset('not-stored')),
          tp(_photo('by-id', asset: 'x', w: 1), local: _asset('x')),
          // Paired by the second alone: only when it agrees in size.
          tp(_photo('same-size', asset: 'old'), local: _asset('y')),
          tp(_photo('other-picture', asset: 'old2', w: 9), local: _asset('z')),
        ]),
        ['own', 'by-id', 'same-size']);
  });

  test('an album says whose it is and what I may do', () {
    SharedAlbum album(Map<String, dynamic> j) => SharedAlbum.fromJson({
          'id': 'a',
          'name': 'n',
          'created_at': '2026-09-01T00:00:00Z',
          'updated_at': '2026-09-01T00:00:00Z',
          ...j,
        });
    final shared =
        album({'owner_name': '老板', 'audience': 'all', 'my_role': 'viewer'});
    expect(shared.sharingLabel, '来自 老板 · 所有用户可见');
    expect((shared.canAdd, shared.canManage), (false, false));
    final added = album({'my_role': 'contributor'});
    expect((added.canAdd, added.canManage), (true, false));
    // A node too old to say hides nothing.
    expect((album({}).canAdd, album({}).canManage), (true, true));
  });

  testWidgets('the owner shares with one user, then with everyone', (t) async {
    final node = _Node('老板');
    await _pumpPanel(t, node, _album());
    expect(find.text('老板'), findsNothing); // nobody shares with themselves

    await t.tap(find.byKey(const ValueKey('album-role-小李')));
    await t.pumpAndSettle();
    await t.tap(find.text('可以看').last);
    await t.pumpAndSettle();
    expect(node.roles['小李'], AlbumRole.viewer);

    await t.tap(find.byKey(const ValueKey('album-role-小李')));
    await t.pumpAndSettle();
    await t.tap(find.text('不共享').last);
    await t.pumpAndSettle();
    expect(node.roles.containsKey('小李'), isFalse);

    await t.tap(find.byKey(const ValueKey('album-everyone')));
    await t.pumpAndSettle();
    expect(node.everyone, isTrue);
    expect(find.byKey(const ValueKey('album-role-小李')), findsNothing);
  });

  testWidgets('with no other user it says how to get one', (t) async {
    await _pumpPanel(t, _Node('老板', users: ['老板']), _album());
    expect(find.textContaining('用户管理'), findsOneWidget);
  });

  testWidgets('someone it is shared with can look and leave', (t) async {
    final node = _Node('小李')..roles['小李'] = AlbumRole.contributor;
    var left = false;
    await _pumpPanel(t, node, _album(role: AlbumRole.contributor, owner: '老板'),
        onLeft: () => left = true);
    expect(find.byKey(const ValueKey('album-everyone')), findsNothing);
    expect(find.text('小李（你）'), findsOneWidget);
    await t.tap(find.byKey(const ValueKey('album-leave')));
    await t.pumpAndSettle();
    expect(left, isTrue);
    expect(node.roles.containsKey('小李'), isFalse);
  });

  testWidgets('adding to an album offers only those I may add to', (t) async {
    final node = _Node('老板');
    await t.pumpWidget(MaterialApp(
      home: Scaffold(
        body: Builder(
          builder: (context) => TextButton(
            onPressed: () =>
                showAddToAlbum(context, api: node, photoIds: ['p1']),
            child: const Text('go'),
          ),
        ),
      ),
    ));
    await t.tap(find.text('go'));
    await t.pumpAndSettle();
    expect(find.text('只能看的'), findsNothing);
    await t.tap(find.text('出游'));
    await t.pumpAndSettle();
    expect(node.added, {
      'a1': ['p1']
    });
    expect(find.text('已加入相册'), findsOneWidget);
  });
}
