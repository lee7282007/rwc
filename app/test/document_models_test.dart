import 'package:flutter_test/flutter_test.dart';
import 'package:rwc_app/documents/document_models.dart';

void main() {
  test('wiki links become links the page catches', () {
    final md = wikiLinkify('见 [[宋人文集]] 和 [[古籍 项目|这个项目]]。');
    expect(md,
        '见 [宋人文集](wiki:${Uri.encodeComponent('宋人文集')}) 和 [这个项目](wiki:${Uri.encodeComponent('古籍 项目')})。');
    expect(wikiSlugOfLink('wiki:${Uri.encodeComponent('古籍 项目')}'), '古籍 项目');
    expect(wikiSlugOfLink('https://example.com'), isNull);
  });

  test('a document as the node sends it', () {
    final d = Doc.fromJson({
      'id': 7,
      'folder': '',
      'name': '通知.pdf',
      'ext': 'pdf',
      'size': 2048,
      'source': 'wechat',
      'source_ref': 'c1@chatroom',
      'source_name': '经开区群',
      'rev': 1,
      'text_status': 'ok',
      'sent_at': '2026-12-01T08:00:00Z',
      'sources': [
        {'source': 'wechat', 'source_ref': 'c1@chatroom'}
      ],
    });
    expect(d.isWechat, isTrue);
    expect(d.place, '微信「经开区群」');
    expect(d.when, isNotNull);
    expect(d.sources.single.source, docSourceWechat);
    expect(formatDocSize(d.size), '2 KB');
  });

  test('how far 文档检索 has got', () {
    expect(const DocOverview(textEnabled: false).textLine, contains('只按文件名'));
    expect(const DocOverview(textEnabled: true).textLine, isNull);
    expect(
        const DocOverview(
            textEnabled: true,
            text: {'ok': 3, 'truncated': 1, 'pending': 2}).textLine,
        '正文已读 4 份，还有 2 份待读');
  });

  test('a wiki page with a document among its sources', () {
    final v = WikiPageView.fromJson({
      'page': {
        'slug': '古籍项目',
        'kind': 'project',
        'body': 'x',
        'sources': ['doc:1 方案'],
        'rev': 2
      },
      'links': [],
      'missing': ['宋人文集'],
      'backlinks': ['张三'],
      'sources': [
        {'text': 'doc:1 方案', 'document_id': 1, 'document_name': '方案.docx'},
        {'text': 'doc:9', 'document_id': 9, 'missing': true},
      ],
    });
    expect(v.page.display, '古籍项目');
    expect(v.sources.first.documentName, '方案.docx');
    expect(v.sources.last.missing, isTrue);
    expect(v.missing, ['宋人文集']);
  });
}
