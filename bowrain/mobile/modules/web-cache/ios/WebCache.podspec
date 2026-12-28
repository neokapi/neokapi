Pod::Spec.new do |s|
  s.name           = 'WebCache'
  s.version        = '1.0.0'
  s.summary        = 'Turns off the web cache of the Bowrain app on iOS.'
  s.license        = 'Apache-2.0'
  s.author         = 'neokapi'
  s.homepage       = 'https://github.com/neokapi/neokapi'
  s.platforms      = { :ios => '16.4' }
  s.source         = { git: 'https://github.com/neokapi/neokapi.git' }
  s.static_framework = true

  s.dependency 'ExpoModulesCore'

  s.source_files = '**/*.swift'
  s.pod_target_xcconfig = { 'DEFINES_MODULE' => 'YES' }
end
