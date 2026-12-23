import 'dart:isolate';

import 'package:flutter/services.dart';
import 'package:flutter_contacts/flutter_contacts.dart' as fc;
import 'package:flutter_test/flutter_test.dart';
import 'package:rwc_app/services/contacts_reader.dart';
import 'package:rwc_app/services/phone_sync_models.dart';

// iOS CNContact / CNGroup identifiers.
const heWeiId = '410FE041-5C4E-48DA-B4DE-04C15EA3DBAC:ABPerson';
const courierId = '7A2B9C4D-1E3F-4A5B-8C6D-9E0F1A2B3C4D:ABPerson';
const colleaguesGroupId = '9C1D2E3F-4A5B-4C6D-8E7F-9A0B1C2D3E4F:ABGroup';
const productGroupId = '2B3C4D5E-6F70-4819-A2B3-C4D5E6F70819:ABGroup';

const contactWireKeys = {
  'key',
  'display_name',
  'name',
  'phones',
  'emails',
  'addresses',
  'organizations',
  'dates',
  'websites',
  'social',
  'relations',
  'groups',
  'avatar',
};

/// The start of a JPEG thumbnail (FF D8 FF E0 … "JFIF").
final jpegHead = Uint8List.fromList(
    [0xFF, 0xD8, 0xFF, 0xE0, 0x00, 0x10, 0x4A, 0x46, 0x49, 0x46]);

fc.Contact heWei() => fc.Contact(
      id: heWeiId,
      displayName: '何伟',
      name: const fc.Name(
          first: '伟', last: '何', phoneticFirst: 'wei', phoneticLast: 'he'),
      phones: const [
        fc.Phone(
            number: '+86 138-0013-8000', label: fc.Label(fc.PhoneLabel.mobile)),
        fc.Phone(
            number: '010-12345678',
            label: fc.Label(fc.PhoneLabel.custom, '工作2')),
      ],
      emails: const [
        fc.Email(
            address: 'hewei@example.com', label: fc.Label(fc.EmailLabel.work)),
      ],
      addresses: const [
        fc.Address(
            street: '中关村大街 1 号',
            city: '北京',
            state: '北京',
            postalCode: '100080',
            country: '中国',
            isoCountryCode: 'cn',
            label: fc.Label(fc.AddressLabel.work)),
      ],
      organizations: const [
        fc.Organization(name: '某某科技', departmentName: '产品部', jobTitle: '产品经理'),
      ],
      events: const [
        fc.Event(
            year: 1990,
            month: 2,
            day: 29,
            label: fc.Label(fc.EventLabel.birthday)),
        fc.Event(month: 5, day: 20, label: fc.Label(fc.EventLabel.anniversary)),
      ],
      socialMedias: const [
        fc.SocialMedia(
            username: '12345', label: fc.Label(fc.SocialMediaLabel.qq)),
      ],
      photo: fc.Photo(thumbnail: jpegHead),
    );

class FakeContactsSource implements ContactsSource {
  FakeContactsSource({
    this.status = fc.PermissionStatus.granted,
    this.afterRequest = fc.PermissionStatus.granted,
    this.contacts = const [],
    this.groupList = const [],
    this.members = const {},
    this.groupsError,
  });

  final fc.PermissionStatus status;
  final fc.PermissionStatus afterRequest;
  final List<fc.Contact> contacts;
  final List<fc.Group> groupList;
  final Map<String, List<String>> members;
  final Object? groupsError;
  final List<String> calls = [];

  @override
  Future<fc.PermissionStatus> check() async {
    calls.add('check');
    return status;
  }

  @override
  Future<fc.PermissionStatus> request() async {
    calls.add('request');
    return afterRequest;
  }

  @override
  Future<void> openSettings() async => calls.add('settings');

  @override
  Future<List<fc.Contact>> getAll() async {
    calls.add('getAll');
    return contacts;
  }

  @override
  Future<List<fc.Group>> groups() async {
    calls.add('groups');
    if (groupsError != null) throw groupsError!;
    return groupList;
  }

  @override
  Future<List<String>> memberIds(String groupId) async {
    calls.add('members $groupId');
    return members[groupId] ?? const [];
  }
}

void main() {
  group('contactFields', () {
    test('every field in the wire shape, custom labels, no-year date', () {
      final f = contactFields(heWei(), const ['同事', '产品组'], android: false);
      expect(f, {
        'key': heWeiId,
        'display_name': '何伟',
        'name': {
          'given': '伟',
          'middle': '',
          'family': '何',
          'prefix': '',
          'suffix': '',
          'nickname': '',
          'phonetic_given': 'wei',
          'phonetic_middle': '',
          'phonetic_family': 'he',
        },
        'phones': [
          {'value': '+86 138-0013-8000', 'label': 'mobile', 'custom_label': ''},
          {'value': '010-12345678', 'label': 'custom', 'custom_label': '工作2'},
        ],
        'emails': [
          {'value': 'hewei@example.com', 'label': 'work', 'custom_label': ''},
        ],
        'addresses': [
          {
            'formatted': '',
            'street': '中关村大街 1 号',
            'city': '北京',
            'state': '北京',
            'postal_code': '100080',
            'country': '中国',
            'label': 'work',
            'custom_label': '',
          },
        ],
        'organizations': [
          {'company': '某某科技', 'department': '产品部', 'job_title': '产品经理'},
        ],
        'dates': [
          {
            'year': 1990,
            'month': 2,
            'day': 29,
            'label': 'birthday',
            'custom_label': '',
          },
          {
            'year': 0,
            'month': 5,
            'day': 20,
            'label': 'anniversary',
            'custom_label': '',
          },
        ],
        'websites': [],
        'social': [
          {'value': '12345', 'label': 'qq', 'custom_label': ''},
        ],
        'relations': [],
        'groups': ['产品组', '同事'],
        'avatar': '/9j/4AAQSkZJRg==',
      });
      expect(f.containsKey('fp'), isFalse);
    });

    test('no photo, no name: empty strings, never null', () {
      const c = fc.Contact(
        id: courierId,
        organizations: [fc.Organization(name: '顺丰速运')],
        phones: [
          fc.Phone(number: '95338', label: fc.Label(fc.PhoneLabel.companyMain)),
        ],
        websites: [
          fc.Website(
              url: 'https://www.sf-express.com',
              label: fc.Label(fc.WebsiteLabel.homepage)),
        ],
        relations: [
          fc.Relation(name: '王芳', label: fc.Label(fc.RelationLabel.assistant)),
        ],
      );
      final f = contactFields(c, const [], android: false);
      expect(f['display_name'], '顺丰速运');
      expect(f['avatar'], '');
      expect(f['groups'], isEmpty);
      expect((f['name'] as Map).values.toSet(), {''});
      expect(f['websites'], [
        {
          'value': 'https://www.sf-express.com',
          'label': 'homepage',
          'custom_label': '',
        },
      ]);
      expect(f['relations'], [
        {'value': '王芳', 'label': 'assistant', 'custom_label': ''},
      ]);
    });

    test('display name falls back to company, then phone, then email', () {
      String shown(fc.Contact c) =>
          contactFields(c, const [], android: false)['display_name'] as String;
      expect(
          shown(const fc.Contact(
              id: 'a',
              displayName: '  ',
              phones: [fc.Phone(number: '+86 139 1234 5678')])),
          '+86 139 1234 5678');
      expect(
          shown(const fc.Contact(
              id: 'b', emails: [fc.Email(address: 'lisa@example.com')])),
          'lisa@example.com');
      expect(shown(const fc.Contact(id: 'c')), '');
    });
  });

  group('contactKey', () {
    const android = fc.Contact(
      id: '1467',
      displayName: '何伟',
      android: fc.AndroidData(
          identifiers:
              fc.AndroidIdentifiers(lookupKey: '1467i3b9a8c1d0f2e4a51')),
    );

    test('Android uses the permanent lookupKey, iOS the id', () {
      expect(contactKey(android, android: true), '1467i3b9a8c1d0f2e4a51');
      expect(contactKey(android, android: false), '1467');
      expect(contactKey(heWei(), android: false), heWeiId);
      expect(contactFields(android, const [], android: true)['key'],
          '1467i3b9a8c1d0f2e4a51');
    });

    test('Android: no lookupKey falls back to the id, an empty one skips', () {
      expect(
          contactKey(const fc.Contact(id: '1468', displayName: '李娜'),
              android: true),
          '1468');
      // §8.4: lookupKey ?? id, then null/empty → skip. The plugin reads
      // LOOKUP_KEY with getStringOrNull, so '' never comes from a real row.
      expect(
          contactKey(
              const fc.Contact(
                  id: '1469',
                  displayName: '王芳',
                  android: fc.AndroidData(
                      identifiers: fc.AndroidIdentifiers(lookupKey: ''))),
              android: true),
          isNull);
    });

    test('no id at all: no key', () {
      expect(contactKey(const fc.Contact(displayName: '李娜'), android: false),
          isNull);
      expect(
          contactKey(const fc.Contact(id: '', displayName: '李娜'),
              android: false),
          isNull);
    });
  });

  group('contactsAccessOf', () {
    test('limited access reads what the user shared', () {
      expect(contactsAccessOf(fc.PermissionStatus.granted),
          PhoneDataAccess.granted);
      expect(contactsAccessOf(fc.PermissionStatus.limited),
          PhoneDataAccess.granted);
      expect(contactsAccessOf(fc.PermissionStatus.notDetermined),
          PhoneDataAccess.notDetermined);
      for (final s in [
        fc.PermissionStatus.denied,
        fc.PermissionStatus.permanentlyDenied,
        fc.PermissionStatus.restricted,
      ]) {
        expect(contactsAccessOf(s), PhoneDataAccess.denied, reason: '$s');
      }
    });
  });

  group('ContactsReader.access', () {
    test('asks only with prompt, when not yet asked or denied once', () async {
      final notAsked =
          FakeContactsSource(status: fc.PermissionStatus.notDetermined);
      final reader = ContactsReader(source: notAsked, android: false);
      expect(await reader.access(prompt: false), PhoneDataAccess.notDetermined);
      expect(await reader.access(prompt: true), PhoneDataAccess.granted);
      expect(notAsked.calls, ['check', 'check', 'request']);

      // Android: the first "deny" can be asked again.
      final deniedOnce = FakeContactsSource(
          status: fc.PermissionStatus.denied,
          afterRequest: fc.PermissionStatus.permanentlyDenied);
      expect(
          await ContactsReader(source: deniedOnce, android: true)
              .access(prompt: true),
          PhoneDataAccess.denied);
      expect(deniedOnce.calls, ['check', 'request']);
    });

    test('permanently denied: no prompt and nothing read', () async {
      final source =
          FakeContactsSource(status: fc.PermissionStatus.permanentlyDenied);
      expect(
          await ContactsReader(source: source, android: false)
              .access(prompt: true),
          PhoneDataAccess.denied);
      expect(source.calls, ['check']);
    });

    test('openSettings opens the app settings', () async {
      final source = FakeContactsSource();
      await ContactsReader(source: source, android: false).openSettings();
      expect(source.calls, ['settings']);
    });
  });

  group('ContactsReader.readAll', () {
    test('plain records with sorted group names, sendable to an isolate',
        () async {
      const courier = fc.Contact(
          id: courierId,
          organizations: [fc.Organization(name: '顺丰速运')],
          phones: [fc.Phone(number: '95338')]);
      final source = FakeContactsSource(
        contacts: [heWei(), courier, const fc.Contact(displayName: '无 id')],
        groupList: const [
          fc.Group(id: colleaguesGroupId, name: '同事'),
          fc.Group(id: productGroupId, name: '产品组'),
          fc.Group(name: '没有 id 的分组'),
        ],
        members: const {
          colleaguesGroupId: [heWeiId, courierId],
          productGroupId: [heWeiId],
        },
      );
      final records =
          await ContactsReader(source: source, android: false).readAll();

      expect(records.map((r) => r['key']), [heWeiId, courierId]);
      expect(records[0]['groups'], ['产品组', '同事']);
      expect(records[1]['groups'], ['同事']);
      for (final r in records) {
        expect(r.keys.toSet(), contactWireKeys);
      }
      expect(source.calls, [
        'groups',
        'members $colleaguesGroupId',
        'members $productGroupId',
        'getAll',
      ]);
      final items = await buildSyncItemsOff(records, Isolate.run);
      expect(items.map((i) => i.key), [heWeiId, courierId]);
    });

    test('the same contact twice is sent once', () async {
      final source = FakeContactsSource(contacts: [heWei(), heWei()]);
      final records =
          await ContactsReader(source: source, android: false).readAll();
      expect(records, hasLength(1));
    });

    test('Android: keyed by the lookupKey, groups joined by the row id',
        () async {
      // Group members come back as Contact.id (the row _ID, which changes on
      // backup/restore); the record is keyed by the permanent lookupKey.
      final source = FakeContactsSource(
        contacts: const [
          fc.Contact(
              id: '1467',
              displayName: '何伟',
              phones: [
                fc.Phone(
                    number: '138 0013 8000',
                    label: fc.Label(fc.PhoneLabel.mobile)),
              ],
              android: fc.AndroidData(
                  identifiers: fc.AndroidIdentifiers(
                      lookupKey: '1467i3b9a8c1d0f2e4a51'))),
        ],
        groupList: const [fc.Group(id: '6', name: '同事')],
        members: const {
          '6': ['1467'],
        },
      );
      final records =
          await ContactsReader(source: source, android: true).readAll();
      expect(records.single['key'], '1467i3b9a8c1d0f2e4a51');
      expect(records.single['groups'], ['同事']);
    });

    test('a failed group read fails the whole read', () async {
      final source = FakeContactsSource(
          contacts: [heWei()],
          groupsError: PlatformException(code: 'groups_failed'));
      await expectLater(
          ContactsReader(source: source, android: false).readAll(),
          throwsA(isA<PlatformException>()));
      expect(source.calls, ['groups']);
    });
  });
}
