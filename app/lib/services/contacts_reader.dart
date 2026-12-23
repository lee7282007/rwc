import 'dart:convert';
import 'dart:io' show Platform;

import 'package:flutter_contacts/flutter_contacts.dart' as fc;

import 'app_logger.dart';
import 'phone_sync_models.dart';

/// Everything the node stores, plus the thumbnail and Android's lookupKey.
/// No notes (the spec excludes them; iOS would need an entitlement) and no
/// full-size photo.
const phoneContactProperties = <fc.ContactProperty>{
  fc.ContactProperty.name,
  fc.ContactProperty.phone,
  fc.ContactProperty.email,
  fc.ContactProperty.address,
  fc.ContactProperty.organization,
  fc.ContactProperty.website,
  fc.ContactProperty.socialMedia,
  fc.ContactProperty.event,
  fc.ContactProperty.relation,
  fc.ContactProperty.photoThumbnail,
  fc.ContactProperty.identifiers,
};

/// The contacts plugin calls the reader makes; faked in tests.
abstract class ContactsSource {
  /// FlutterContacts.permissions.check(PermissionType.read)
  Future<fc.PermissionStatus> check();

  /// FlutterContacts.permissions.request(PermissionType.read)
  Future<fc.PermissionStatus> request();

  /// FlutterContacts.permissions.openSettings()
  Future<void> openSettings();

  /// FlutterContacts.getAll(properties: phoneContactProperties)
  Future<List<fc.Contact>> getAll();

  /// FlutterContacts.groups.getAll()
  Future<List<fc.Group>> groups();

  /// Ids of the contacts in one group.
  Future<List<String>> memberIds(String groupId);
}

class FlutterContactsSource implements ContactsSource {
  const FlutterContactsSource();

  @override
  Future<fc.PermissionStatus> check() =>
      fc.FlutterContacts.permissions.check(fc.PermissionType.read);

  @override
  Future<fc.PermissionStatus> request() =>
      fc.FlutterContacts.permissions.request(fc.PermissionType.read);

  @override
  Future<void> openSettings() => fc.FlutterContacts.permissions.openSettings();

  @override
  Future<List<fc.Contact>> getAll() =>
      fc.FlutterContacts.getAll(properties: phoneContactProperties);

  @override
  Future<List<fc.Group>> groups() => fc.FlutterContacts.groups.getAll();

  @override
  Future<List<String>> memberIds(String groupId) async {
    // One call per group, not one per contact; no properties, ids only.
    final members = await fc.FlutterContacts.getAll(
        filter: fc.ContactFilter.group(groupId));
    return [
      for (final c in members)
        if (c.id != null) c.id!,
    ];
  }
}

/// iOS 18's limited access reads the contacts the user shared, so it counts
/// as granted.
PhoneDataAccess contactsAccessOf(fc.PermissionStatus s) => switch (s) {
      fc.PermissionStatus.granted ||
      fc.PermissionStatus.limited =>
        PhoneDataAccess.granted,
      fc.PermissionStatus.notDetermined => PhoneDataAccess.notDetermined,
      fc.PermissionStatus.denied ||
      fc.PermissionStatus.permanentlyDenied ||
      fc.PermissionStatus.restricted =>
        PhoneDataAccess.denied,
    };

/// iOS: Contact.id. Android: the permanent lookupKey (the row id changes on
/// backup/restore), else the id. Null when that is null or empty: skip the
/// contact.
String? contactKey(fc.Contact c, {required bool android}) {
  final key = android ? (c.android?.identifiers?.lookupKey ?? c.id) : c.id;
  return key == null || key.isEmpty ? null : key;
}

Map<String, Object?> _labeled(String value, fc.Label<Enum> label) => {
      'value': value,
      'label': label.label.name,
      'custom_label': label.customLabel ?? '',
    };

String _displayName(fc.Contact c) {
  for (final v in [
    c.displayName,
    if (c.organizations.isNotEmpty) c.organizations.first.name,
    if (c.phones.isNotEmpty) c.phones.first.number,
    if (c.emails.isNotEmpty) c.emails.first.address,
  ]) {
    final t = v?.trim() ?? '';
    if (t.isNotEmpty) return t;
  }
  return '';
}

/// The /api/contacts/items fields of one contact, without 'fp'. [groups] are
/// the names of the groups it belongs to.
Map<String, Object?> contactFields(fc.Contact c, List<String> groups,
    {required bool android}) {
  final n = c.name;
  final thumb = c.photo?.thumbnail;
  return {
    'key': contactKey(c, android: android) ?? '',
    'display_name': _displayName(c),
    'name': {
      'given': n?.first ?? '',
      'middle': n?.middle ?? '',
      'family': n?.last ?? '',
      'prefix': n?.prefix ?? '',
      'suffix': n?.suffix ?? '',
      'nickname': n?.nickname ?? '',
      'phonetic_given': n?.phoneticFirst ?? '',
      'phonetic_middle': n?.phoneticMiddle ?? '',
      'phonetic_family': n?.phoneticLast ?? '',
    },
    'phones': [for (final p in c.phones) _labeled(p.number, p.label)],
    'emails': [for (final e in c.emails) _labeled(e.address, e.label)],
    'addresses': [
      for (final a in c.addresses)
        {
          'formatted': a.formatted ?? '',
          'street': a.street ?? '',
          'city': a.city ?? '',
          'state': a.state ?? '',
          'postal_code': a.postalCode ?? '',
          'country': a.country ?? '',
          'label': a.label.label.name,
          'custom_label': a.label.customLabel ?? '',
        },
    ],
    'organizations': [
      for (final o in c.organizations)
        {
          'company': o.name ?? '',
          'department': o.departmentName ?? '',
          'job_title': o.jobTitle ?? '',
        },
    ],
    'dates': [
      for (final e in c.events)
        {
          'year': e.year ?? 0,
          'month': e.month,
          'day': e.day,
          'label': e.label.label.name,
          'custom_label': e.label.customLabel ?? '',
        },
    ],
    'websites': [for (final w in c.websites) _labeled(w.url, w.label)],
    'social': [for (final s in c.socialMedias) _labeled(s.username, s.label)],
    'relations': [for (final r in c.relations) _labeled(r.name, r.label)],
    'groups': [...groups]..sort(),
    'avatar': thumb == null ? '' : base64Encode(thumb),
  };
}

/// Reads the whole address book (or, with iOS limited access, the shared
/// part) with group names.
class ContactsReader implements PhoneDataReader {
  ContactsReader(
      {ContactsSource source = const FlutterContactsSource(), bool? android})
      : _source = source,
        _android = android ?? Platform.isAndroid;

  final ContactsSource _source;
  final bool _android;

  /// A plugin error propagates: the service saves it as read_failed
  /// (sync) or logs it (the toggle), rather than sending the user to
  /// Settings for a transient failure.
  @override
  Future<PhoneDataAccess> access({required bool prompt}) async {
    var st = await _source.check();
    // Android re-asks after a first "deny"; after the second the system
    // answers permanentlyDenied and only Settings can change it.
    if (prompt &&
        (st == fc.PermissionStatus.notDetermined ||
            st == fc.PermissionStatus.denied)) {
      st = await _source.request();
    }
    return contactsAccessOf(st);
  }

  @override
  Future<List<Map<String, Object?>>> readAll() async {
    // A failed group read throws on purpose: syncing without groups would
    // change every grouped contact's fingerprint.
    final groupsById = <String, List<String>>{};
    final groups = await _source.groups();
    for (final g in groups) {
      final id = g.id;
      if (id == null) continue;
      for (final mid in await _source.memberIds(id)) {
        (groupsById[mid] ??= <String>[]).add(g.name);
      }
    }
    final records = <String, Map<String, Object?>>{};
    for (final c in await _source.getAll()) {
      final key = contactKey(c, android: _android);
      if (key == null) continue;
      records.putIfAbsent(
          key,
          () => contactFields(c, groupsById[c.id] ?? const [],
              android: _android));
    }
    appLog('contacts', '读取联系人 ${records.length} 个，分组 ${groups.length} 个');
    return records.values.toList();
  }

  @override
  Future<void> openSettings() => _source.openSettings();
}
