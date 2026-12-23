# Adds the RecordWidget extension (the 开始录音 home- and lock-screen widget,
# sources in ios/RecordWidget) to the Xcode project and embeds it in Runner.
# Safe to run again.
#
# Release and Profile builds sign it with the App Store profile
# "renwocun RecordWidget AppStore" for com.chengxu.renwocun.RecordWidget,
# which must exist in the developer account and on this Mac first, or
# `flutter build ipa` fails.
#
#   cd app/ios && ruby scripts/add_record_widget.rb
require 'xcodeproj'

IOS = File.expand_path('..', __dir__)
BUNDLE_ID = 'com.chengxu.renwocun.RecordWidget'
PROFILE = 'renwocun RecordWidget AppStore'
TEAM = '9TB3SB6632'

project = Xcodeproj::Project.open(File.join(IOS, 'Runner.xcodeproj'))
if project.targets.any? { |t| t.name == 'RecordWidget' }
  puts 'RecordWidget already in the project'
  exit 0
end
runner = project.targets.find { |t| t.name == 'Runner' } or abort 'no Runner target'

widget = project.new_target(:app_extension, 'RecordWidget', :ios, '15.0', nil, :swift)
# Flutter builds Debug, Release and Profile; new_target makes only the first two.
widget.add_build_configuration('Profile', :release)

group = project.main_group.new_group('RecordWidget', 'RecordWidget')
widget.add_file_references([group.new_reference('RecordWidget.swift')])
group.new_reference('Info.plist')
xcconfig = group.new_reference('RecordWidget.xcconfig')

widget.build_configurations.each do |config|
  config.base_configuration_reference = xcconfig
  s = config.build_settings
  s['PRODUCT_BUNDLE_IDENTIFIER'] = BUNDLE_ID
  s['PRODUCT_NAME'] = '$(TARGET_NAME)'
  s['INFOPLIST_FILE'] = 'RecordWidget/Info.plist'
  s['GENERATE_INFOPLIST_FILE'] = 'NO'
  s['MARKETING_VERSION'] = '$(FLUTTER_BUILD_NAME)'
  s['CURRENT_PROJECT_VERSION'] = '$(FLUTTER_BUILD_NUMBER)'
  s['SWIFT_VERSION'] = '5.0'
  s['IPHONEOS_DEPLOYMENT_TARGET'] = '15.0'
  s['TARGETED_DEVICE_FAMILY'] = '1,2'
  s['SKIP_INSTALL'] = 'YES'
  s['LD_RUNPATH_SEARCH_PATHS'] = ['$(inherited)', '@executable_path/Frameworks',
                                  '@executable_path/../../Frameworks']
  s['DEVELOPMENT_TEAM'] = TEAM
  # Signed like Runner: automatic for Debug, the App Store profile otherwise.
  if config.name == 'Debug'
    s['CODE_SIGN_STYLE'] = 'Automatic'
  else
    s['CODE_SIGN_STYLE'] = 'Manual'
    s['CODE_SIGN_IDENTITY'] = 'Apple Distribution'
    s['PROVISIONING_PROFILE_SPECIFIER'] = PROFILE
  end
end

runner.add_dependency(widget)
embed = runner.new_copy_files_build_phase('Embed Foundation Extensions')
embed.symbol_dst_subfolder_spec = :plug_ins
embed.add_file_reference(widget.product_reference, true).settings =
  { 'ATTRIBUTES' => ['RemoveHeadersOnCopy'] }
# Ahead of Flutter's "Thin Binary" script, or Xcode reports a dependency cycle.
thin = runner.build_phases.find { |p| p.respond_to?(:name) && p.name == 'Thin Binary' }
if thin
  runner.build_phases.delete(embed)
  runner.build_phases.insert(runner.build_phases.index(thin), embed)
end
project.save

# The App Store export signs the widget with its own profile.
export = File.join(IOS, 'ExportOptions-AppStore.plist')
key = 'provisioningProfiles.' + BUNDLE_ID.gsub('.', '\.')
system('plutil', '-remove', key, export, out: File::NULL, err: File::NULL)
system('plutil', '-insert', key, '-string', PROFILE, export) or abort 'ExportOptions update failed'
puts "added RecordWidget (#{BUNDLE_ID}, profile \"#{PROFILE}\")"
