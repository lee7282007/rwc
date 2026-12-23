import 'package:dio/dio.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:rwc_app/services/memo_client.dart';

void main() {
  test('a node with the 备忘录 switched off says where to switch it on', () {
    final req = RequestOptions(path: '/api/memos');
    final off = DioException(
      requestOptions: req,
      response: Response(
        requestOptions: req,
        statusCode: 404,
        data: {
          'error': '插件「备忘录」没有打开：到电脑上 rwc 的「设置 › 插件」里打开',
          'code': 'plugin_off'
        },
      ),
    );
    expect(memoPluginOffMessage(off), contains('设置 › 插件'));
    final down = DioException(
        requestOptions: req, type: DioExceptionType.connectionTimeout);
    expect(memoPluginOffMessage(down), isNull);
    expect(memoPluginOffMessage(StateError('x')), isNull);
  });
}
